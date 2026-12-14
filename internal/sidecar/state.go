package sidecar

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"voodoo/internal/target"
)

const (
	maxStateBytes  = 4 << 20
	maxMetaBytes   = 16 << 10
	maxRevsPerSlot = 32
	maxSlotsPerApp = 128
	indexSuffix    = ".index.json"
	blobDirName    = "blobs"
	blobSuffix     = ".json.gz"
)

type RevisionMeta struct {
	Rev       string          `json:"rev"`
	Seq       int             `json:"seq"`
	SHA256    string          `json:"sha256"`
	RawBytes  int             `json:"rawBytes"`
	GzipBytes int             `json:"gzipBytes"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}

type SlotIndex struct {
	App        string         `json:"app"`
	Slot       string         `json:"slot"`
	HeadRev    string         `json:"headRev,omitempty"`
	ParentSlot string         `json:"parentSlot,omitempty"`
	ParentRev  string         `json:"parentRev,omitempty"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	Revisions  []RevisionMeta `json:"revisions"`
}

type StateSnapshot struct {
	App  string `json:"app"`
	Slot string `json:"slot"`
	RevisionMeta
	Data json.RawMessage `json:"data"`
}

type stateStore struct {
	root string
	mu   sync.Mutex
}

func checkAppSlot(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	app, slot := r.PathValue("app"), r.PathValue("slot")
	if !isValidIdent(app) || !isValidIdent(slot) {
		writeError(w, http.StatusBadRequest, "invalid app or slot id")
		return "", "", false
	}
	return app, slot, true
}

func (st *stateStore) indexPath(app, slot string) string {
	return filepath.Join(st.root, app, slot+indexSuffix)
}

func (st *stateStore) open(app, subdir string, create bool) (*os.Root, error) {
	return target.OpenPrivateDir(filepath.Dir(st.root), filepath.Join(filepath.Base(st.root), app, subdir), create)
}

func (st *stateStore) entries(app string) ([]os.DirEntry, error) {
	dir, err := st.open(app, "", false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return fs.ReadDir(dir.FS(), ".")
}

func (st *stateStore) readBlob(app, digest string) ([]byte, error) {
	dir, err := st.open(app, blobDirName, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return target.ReadPrivate(dir, digest+blobSuffix, maxStateBytes+64<<10)
}

func (st *stateStore) handleListApp(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	if !isValidIdent(app) {
		writeError(w, http.StatusBadRequest, "invalid app id")
		return
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	entries, err := st.entries(app)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"app": app, "slots": []SlotIndex{}})
			return
		}
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}

	slots := make([]SlotIndex, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), indexSuffix) {
			if idx, err := st.readIndexLocked(app, strings.TrimSuffix(ent.Name(), indexSuffix)); err == nil {
				slots = append(slots, idx)
			}
		}
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i].Slot < slots[j].Slot })
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "slots": slots})
}

func (st *stateStore) handleGet(w http.ResponseWriter, r *http.Request) {
	app, slot, ok := checkAppSlot(w, r)
	if !ok {
		return
	}
	revQuery := strings.TrimSpace(r.URL.Query().Get("rev"))
	hist := r.URL.Query().Get("history")

	st.mu.Lock()
	idx, err := st.readIndexLocked(app, slot)
	if err != nil {
		st.mu.Unlock()
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "slot not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}
	if hist == "1" || hist == "true" {
		st.mu.Unlock()
		writeJSON(w, http.StatusOK, idx)
		return
	}

	pos := findRevisionIndex(idx, revQuery)
	if pos < 0 {
		st.mu.Unlock()
		writeError(w, http.StatusNotFound, "revision not found")
		return
	}
	rec := idx.Revisions[pos]
	gzBytes, err := st.readBlob(app, rec.SHA256)
	st.mu.Unlock()
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "snapshot blob missing")
			return
		}
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}

	raw, err := gunzipAndVerify(gzBytes, rec.SHA256)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, StateSnapshot{App: app, Slot: slot, RevisionMeta: rec, Data: json.RawMessage(raw)})
}

func (st *stateStore) handleSave(w http.ResponseWriter, r *http.Request) {
	app, slot, ok := checkAppSlot(w, r)
	if !ok {
		return
	}

	var req struct {
		Data json.RawMessage `json:"data"`
		Meta json.RawMessage `json:"meta"`
	}
	if !readJSONBody(w, r, maxStateBytes+maxMetaBytes+4096, &req) {
		return
	}
	raw, meta := bytes.TrimSpace(req.Data), bytes.TrimSpace(req.Meta)
	if len(raw) == 0 || !json.Valid(raw) {
		writeError(w, http.StatusBadRequest, "data field must be non-empty valid JSON")
		return
	}
	if len(raw) > maxStateBytes || len(meta) > maxMetaBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "snapshot exceeds size limit")
		return
	}
	if len(meta) > 0 && !json.Valid(meta) {
		writeError(w, http.StatusBadRequest, "meta must be valid JSON")
		return
	}

	sha := sha256Hex(raw)
	blobPath := sha + blobSuffix

	st.mu.Lock()
	defer st.mu.Unlock()

	idx, err := st.readIndexLocked(app, slot)
	if err != nil {
		if !os.IsNotExist(err) {
			writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
			return
		}
		if st.countSlotsLocked(app) >= maxSlotsPerApp {
			writeError(w, http.StatusInsufficientStorage, "app slot limit reached")
			return
		}
		idx = SlotIndex{App: app, Slot: slot}
	}

	dir, err := st.open(app, blobDirName, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot open snapshot storage")
		return
	}
	defer dir.Close()
	var gzLen int
	if info, statErr := dir.Lstat(blobPath); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxStateBytes+64<<10 {
		gzLen = int(info.Size())
	} else {
		gzBytes, gErr := gzipData(raw)
		if gErr != nil {
			writeError(w, http.StatusInternalServerError, gErr.Error())
			return
		}
		if err := target.WritePrivate(dir, blobPath, gzBytes); err != nil {
			writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
			return
		}
		gzLen = len(gzBytes)
	}

	seq := 1
	if len(idx.Revisions) > 0 {
		seq = idx.Revisions[len(idx.Revisions)-1].Seq + 1
	}
	now := time.Now().UTC()
	rec := RevisionMeta{
		Rev: fmt.Sprintf("r%04d-%s", seq, sha[:12]), Seq: seq, SHA256: sha,
		RawBytes: len(raw), GzipBytes: gzLen, Meta: append(json.RawMessage(nil), meta...), CreatedAt: now,
	}
	idx.Revisions = append(idx.Revisions, rec)
	trimmed := len(idx.Revisions) > maxRevsPerSlot
	if trimmed {
		idx.Revisions = append([]RevisionMeta(nil), idx.Revisions[len(idx.Revisions)-maxRevsPerSlot:]...)
	}
	idx.HeadRev, idx.UpdatedAt = rec.Rev, now

	if err := st.writeIndexLocked(idx); err != nil {
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}
	if trimmed {
		st.gcBlobsLocked(app)
	}
	writeJSON(w, http.StatusOK, struct {
		App  string `json:"app"`
		Slot string `json:"slot"`
		RevisionMeta
	}{App: app, Slot: slot, RevisionMeta: rec})
}

func (st *stateStore) handleBranch(w http.ResponseWriter, r *http.Request) {
	app, slot, ok := checkAppSlot(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
		Rev  string `json:"rev"`
	}
	if !readJSONBody(w, r, 16<<10, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !isValidIdent(req.Name) || req.Name == slot {
		writeError(w, http.StatusBadRequest, "invalid branch name")
		return
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	if _, err := st.readIndexLocked(app, req.Name); !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusConflict, "target branch slot already exists or is inaccessible")
		return
	}
	if st.countSlotsLocked(app) >= maxSlotsPerApp {
		writeError(w, http.StatusInsufficientStorage, "app slot limit reached")
		return
	}
	srcIdx, err := st.readIndexLocked(app, slot)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "source slot not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}
	pos := findRevisionIndex(srcIdx, strings.TrimSpace(req.Rev))
	if pos < 0 {
		writeError(w, http.StatusNotFound, "source revision not found")
		return
	}

	revs := append([]RevisionMeta(nil), srcIdx.Revisions[:pos+1]...)
	head := revs[len(revs)-1].Rev
	branched := SlotIndex{
		App: app, Slot: req.Name, HeadRev: head, ParentSlot: slot,
		ParentRev: head, UpdatedAt: time.Now().UTC(), Revisions: revs,
	}
	if err := st.writeIndexLocked(branched); err != nil {
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}
	writeJSON(w, http.StatusCreated, branched)
}

func (st *stateStore) handleDelete(w http.ResponseWriter, r *http.Request) {
	app, slot, ok := checkAppSlot(w, r)
	if !ok {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()

	dir, err := st.open(app, "", false)
	if err == nil {
		defer dir.Close()
		var info os.FileInfo
		if info, err = dir.Lstat(slot + indexSuffix); err == nil {
			if !info.Mode().IsRegular() {
				writeError(w, http.StatusInternalServerError, "invalid snapshot index")
				return
			}
			err = dir.Remove(slot + indexSuffix)
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "slot not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "snapshot storage unavailable or corrupt")
		return
	}
	st.gcBlobsLocked(app)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "app": app, "slot": slot})
}

func (st *stateStore) readIndexLocked(app, slot string) (SlotIndex, error) {
	dir, err := st.open(app, "", false)
	if err != nil {
		return SlotIndex{}, err
	}
	defer dir.Close()
	raw, err := target.ReadPrivate(dir, slot+indexSuffix, maxStateBytes)
	if err != nil {
		return SlotIndex{}, err
	}
	var idx SlotIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return SlotIndex{}, err
	}
	if idx.App != app || idx.Slot != slot || len(idx.Revisions) > maxRevsPerSlot {
		return SlotIndex{}, errors.New("invalid snapshot index")
	}
	for _, rev := range idx.Revisions {
		if len(rev.SHA256) != 64 || strings.Trim(rev.SHA256, "0123456789abcdef") != "" {
			return SlotIndex{}, errors.New("invalid snapshot digest")
		}
	}
	return idx, nil
}

func (st *stateStore) writeIndexLocked(idx SlotIndex) error {
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	dir, err := st.open(idx.App, "", true)
	if err != nil {
		return err
	}
	defer dir.Close()
	return target.WritePrivate(dir, idx.Slot+indexSuffix, raw)
}

func (st *stateStore) countSlotsLocked(app string) int {
	entries, err := st.entries(app)
	if err != nil {
		return 0
	}
	n := 0
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), indexSuffix) {
			n++
		}
	}
	return n
}

func (st *stateStore) gcBlobsLocked(app string) {
	entries, err := st.entries(app)
	if err != nil {
		return
	}
	referenced := make(map[string]struct{})
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), indexSuffix) {
			continue
		}
		idx, err := st.readIndexLocked(app, strings.TrimSuffix(ent.Name(), indexSuffix))
		if err != nil {
			return
		} // An unreadable branch may still own a blob.
		for _, rec := range idx.Revisions {
			referenced[rec.SHA256] = struct{}{}
		}
	}
	dir, err := st.open(app, blobDirName, false)
	if err != nil {
		return
	}
	defer dir.Close()
	blobs, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return
	}
	for _, b := range blobs {
		digest, ok := strings.CutSuffix(b.Name(), blobSuffix)
		if !ok || !b.Type().IsRegular() || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			continue
		}
		if _, keep := referenced[digest]; !keep {
			_ = dir.Remove(b.Name())
		}
	}
}

func findRevisionIndex(idx SlotIndex, rev string) int {
	if len(idx.Revisions) == 0 {
		return -1
	}
	target := rev
	if target == "" {
		target = idx.HeadRev
	}
	if target == "" {
		return len(idx.Revisions) - 1
	}
	for i := len(idx.Revisions) - 1; i >= 0; i-- {
		if idx.Revisions[i].Rev == target {
			return i
		}
	}
	match := -1
	for i, r := range idx.Revisions {
		if strings.HasPrefix(r.SHA256, target) {
			if match >= 0 {
				return -1
			}
			match = i
		}
	}
	return match
}

func gzipData(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipAndVerify(gzBytes []byte, wantSHA string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, fmt.Errorf("corrupt snapshot blob: %w", err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(io.LimitReader(gz, maxStateBytes+1))
	if err != nil {
		return nil, fmt.Errorf("snapshot read error: %w", err)
	}
	if len(raw) > maxStateBytes {
		return nil, errors.New("snapshot exceeds 4 MiB integrity cap")
	}
	if sha256Hex(raw) != wantSHA {
		return nil, errors.New("snapshot sha256 integrity verification failed")
	}
	return raw, nil
}
