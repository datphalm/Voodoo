package electron

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"voodoo/internal/target"
)

// Electron embeds this 32-byte ASCII sentinel immediately before [version, len, fuses...].
var fuseSentinel = []byte("dL7pKGdnNz796PbbjQWNKmHXBZaB9tsX")

type byteRange struct {
	off  int64
	size int64
}

type ResourceInfo struct {
	AsarPath               string
	HasUnpackedApp         bool
	HasAsarIntegrityHeader bool
	Name                   string
	Version                string
}

func ReadFuses(exePath string) (target.FuseProfile, error) {
	f, err := os.Open(exePath)
	if err != nil {
		return target.FuseProfile{}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return target.FuseProfile{}, err
	}
	fileSize := st.Size()

	buf := make([]byte, 256*1024)
	for _, r := range dataSectionRanges(f, fileSize) {
		if prof, ok := scanRangeForFuses(io.NewSectionReader(f, r.off, r.size), r.size, buf); ok {
			return prof, nil
		}
	}
	if prof, ok := scanRangeForFuses(io.NewSectionReader(f, 0, fileSize), fileSize, buf); ok {
		return prof, nil
	}
	return target.FuseProfile{}, nil
}

func dataSectionRanges(f *os.File, fileSize int64) []byteRange {
	var magic [4]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		return nil
	}

	var out []byteRange
	switch {
	case magic[0] == 'M' && magic[1] == 'Z':
		if pef, err := pe.NewFile(f); err == nil {
			for _, s := range pef.Sections {
				out = appendDataRange(out, s.Name, int64(s.Offset), int64(s.Size), fileSize)
			}
		}
	case bytes.Equal(magic[:], []byte{0x7f, 'E', 'L', 'F'}):
		if ef, err := elf.NewFile(f); err == nil {
			for _, s := range ef.Sections {
				out = appendDataRange(out, s.Name, int64(s.Offset), int64(s.Size), fileSize)
			}
		}
	default:
		if mf, err := macho.NewFile(f); err == nil {
			for _, s := range mf.Sections {
				out = appendDataRange(out, s.Name, int64(s.Offset), int64(s.Size), fileSize)
			}
		}
	}
	return out
}

func appendDataRange(out []byteRange, name string, off, size, fileSize int64) []byteRange {
	switch name {
	case ".rdata", "_RDATA", ".rodata", ".data", "__const", "__data_const":
		if off >= 0 && size > 0 && off <= fileSize-size {
			return append(out, byteRange{off: off, size: size})
		}
	}
	return out
}

func scanRangeForFuses(r io.ReaderAt, size int64, buf []byte) (target.FuseProfile, bool) {
	const overlap = 31 // Sentinel is 32 bytes; 31-byte overlap prevents missed boundary matches.
	if len(buf) <= overlap || size < int64(len(fuseSentinel)+3) {
		return target.FuseProfile{}, false
	}

	carry := 0
	for pos := int64(0); pos < size; {
		toRead := min(len(buf)-carry, int(size-pos))
		n, _ := r.ReadAt(buf[carry:carry+toRead], pos)
		if n == 0 {
			break
		}
		valid := carry + n
		for start := 0; start < valid; {
			idx := bytes.Index(buf[start:valid], fuseSentinel)
			if idx < 0 {
				break
			}
			start += idx
			var wire [32 + 2 + 255]byte
			wn, _ := r.ReadAt(wire[:], pos-int64(carry)+int64(start))
			start += len(fuseSentinel)
			if prof, ok := decodeFuseWire(wire[:wn]); ok {
				return prof, true
			}
		}
		pos += int64(n)
		if valid > overlap {
			copy(buf[:overlap], buf[valid-overlap:valid])
			carry = overlap
		} else {
			carry = valid
		}
	}
	return target.FuseProfile{}, false
}

func decodeFuseWire(wire []byte) (target.FuseProfile, bool) {
	if len(wire) < len(fuseSentinel)+3 || !bytes.Equal(wire[:len(fuseSentinel)], fuseSentinel) {
		return target.FuseProfile{}, false
	}
	ver := wire[len(fuseSentinel)]
	n := int(wire[len(fuseSentinel)+1])
	if ver != 1 || n <= 0 || len(fuseSentinel)+2+n > len(wire) {
		return target.FuseProfile{}, false
	}
	raw := wire[len(fuseSentinel)+2 : len(fuseSentinel)+2+n]
	return target.FuseProfile{
		Present:                     true,
		Version:                     ver,
		Raw:                         string(raw),
		RunAsNode:                   fuseAt(raw, 0),
		CookieEncryption:            fuseAt(raw, 1),
		NodeOptions:                 fuseAt(raw, 2),
		NodeCliInspect:              fuseAt(raw, 3),
		AsarIntegrity:               fuseAt(raw, 4),
		OnlyLoadAppFromAsar:         fuseAt(raw, 5),
		BrowserV8Snapshot:           fuseAt(raw, 6),
		GrantFileProtocolPrivileges: fuseAt(raw, 7),
		WasmTrapHandlers:            fuseAt(raw, 8),
	}, true
}

func fuseAt(raw []byte, idx int) target.FuseState {
	if idx >= len(raw) {
		return target.FuseUnknown
	}
	switch raw[idx] {
	case '0':
		return target.FuseDisabled
	case '1':
		return target.FuseEnabled
	case 'r':
		return target.FuseRemoved
	case 'i':
		return target.FuseInherit
	default:
		return target.FuseUnknown
	}
}

func InspectResources(resDir string) ResourceInfo {
	var info ResourceInfo
	if resDir == "" {
		return info
	}

	asarPath := filepath.Join(resDir, "app.asar")
	if st, err := os.Stat(asarPath); err == nil && !st.IsDir() {
		info.AsarPath = asarPath
		readAsarMetadata(asarPath, st.Size(), &info)
	}

	appPkg := filepath.Join(resDir, "app", "package.json")
	if st, err := os.Stat(appPkg); err == nil && st.Mode().IsRegular() {
		info.HasUnpackedApp = true
		if data, err := readPackage(appPkg); err == nil {
			applyPackageJSON(data, &info)
		}
	} else if st, err := os.Stat(filepath.Join(resDir, "app")); err == nil && st.IsDir() {
		info.HasUnpackedApp = true
	}

	if bi, err := readPackage(filepath.Join(resDir, "build_info.json")); err == nil {
		var buildInfo struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(bi, &buildInfo) == nil && buildInfo.Version != "" {
			info.Version = buildInfo.Version
		}
	}
	if info.Version == "" {
		if raw, err := readPackage(filepath.Join(filepath.Dir(resDir), "version")); err == nil && len(raw) <= 64 {
			info.Version = strings.TrimSpace(string(raw))
		}
	}
	return info
}

func readAsarMetadata(asarPath string, fileSize int64, info *ResourceInfo) {
	f, err := os.Open(asarPath)
	if err != nil {
		return
	}
	defer f.Close()

	var hdr [16]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return
	}
	p0 := binary.LittleEndian.Uint32(hdr[0:4])
	p1 := binary.LittleEndian.Uint32(hdr[4:8])
	strLen := binary.LittleEndian.Uint32(hdr[12:16])
	if p0 != 4 || p1 < 8 || strLen == 0 || strLen > 16<<20 || int64(16)+int64(strLen) > fileSize {
		return
	}

	jsonBuf := make([]byte, strLen)
	if _, err := io.ReadFull(f, jsonBuf); err != nil {
		return
	}
	info.HasAsarIntegrityHeader = bytes.Contains(jsonBuf, []byte(`"integrity"`))

	var index struct {
		Files map[string]struct {
			Size   int    `json:"size"`
			Offset string `json:"offset"`
		} `json:"files"`
	}
	if json.Unmarshal(jsonBuf, &index) != nil {
		return
	}
	pkgEntry, ok := index.Files["package.json"]
	if !ok || pkgEntry.Size <= 0 || pkgEntry.Size > 128*1024 {
		return
	}
	off, err := strconv.ParseInt(pkgEntry.Offset, 10, 64)
	if err != nil || off < 0 {
		return
	}
	dataBase := int64(8) + int64(p1)
	if off > fileSize-dataBase-int64(pkgEntry.Size) {
		return
	}
	pkgBuf := make([]byte, pkgEntry.Size)
	if _, err := f.ReadAt(pkgBuf, dataBase+off); err != nil {
		return
	}
	applyPackageJSON(pkgBuf, info)
}

func applyPackageJSON(data []byte, info *ResourceInfo) {
	var pkg struct {
		Name        string `json:"name"`
		ProductName string `json:"productName"`
		Version     string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return
	}
	if info.Name == "" {
		if pkg.ProductName != "" {
			info.Name = pkg.ProductName
		} else {
			info.Name = pkg.Name
		}
	}
	if info.Version == "" {
		info.Version = pkg.Version
	}
}

func ComputeVectors(app target.App) []string {
	vectors := []string{"cdp"}
	if app.AsarPath != "" && app.Fuses.AsarIntegrity != target.FuseEnabled {
		vectors = append(vectors, "asar-patch")
	}
	if app.Fuses.OnlyLoadAppFromAsar != target.FuseEnabled {
		vectors = append(vectors, "app-dir")
	}
	if !app.Fuses.Present || app.Fuses.NodeOptions == target.FuseEnabled {
		vectors = append(vectors, "node-options")
	}
	if !app.Fuses.Present || app.Fuses.NodeCliInspect == target.FuseEnabled {
		vectors = append(vectors, "node-inspect")
	}
	return vectors
}

// CompareVersion ranks versioned directory names (e.g. app-1.0.9273 > app-1.0.9272) without allocating.
func CompareVersion(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) || ib < len(b) {
		va, oka := nextInt(a, &ia)
		vb, okb := nextInt(b, &ib)
		if !oka && !okb {
			break
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return strings.Compare(a, b)
}

func nextInt(s string, pos *int) (int, bool) {
	i := *pos
	for i < len(s) && (s[i] < '0' || s[i] > '9') {
		i++
	}
	if i >= len(s) {
		*pos = i
		return 0, false
	}
	val := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		val = val*10 + int(s[i]-'0')
		i++
	}
	*pos = i
	return val, true
}
