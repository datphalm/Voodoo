package electron

import (
	"bytes"
	"testing"

	"voodoo/internal/target"
)

func TestScanRangeForFusesChunkBoundaryAndLengths(t *testing.T) {
	tests := []struct {
		name     string
		prefix   int
		raw      string
		wantNode target.FuseState
		wantAsar target.FuseState
		wantWasm target.FuseState
	}{
		{
			name:     "discord 9-byte boundary straddle",
			prefix:   256*1024 - 16,
			raw:      "001000011",
			wantNode: target.FuseEnabled,
			wantAsar: target.FuseDisabled,
			wantWasm: target.FuseEnabled,
		},
		{
			name:     "gemini 9-byte asar locked",
			prefix:   128,
			raw:      "010011001",
			wantNode: target.FuseDisabled,
			wantAsar: target.FuseEnabled,
			wantWasm: target.FuseEnabled,
		},
		{
			name:     "zalo 7-byte legacy fuse table",
			prefix:   512,
			raw:      "1111000",
			wantNode: target.FuseEnabled,
			wantAsar: target.FuseDisabled,
			wantWasm: target.FuseUnknown,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, tc.prefix+len(fuseSentinel)+2+len(tc.raw)+64)
			off := tc.prefix
			copy(data[off:], fuseSentinel)
			off += len(fuseSentinel)
			data[off] = 1
			data[off+1] = byte(len(tc.raw))
			copy(data[off+2:], tc.raw)

			buf := make([]byte, 256*1024)
			prof, ok := scanRangeForFuses(bytes.NewReader(data), int64(len(data)), buf)
			if !ok {
				t.Fatalf("expected fuse block to decode")
			}
			if prof.Raw != tc.raw {
				t.Fatalf("Raw = %q, want %q", prof.Raw, tc.raw)
			}
			if prof.NodeOptions != tc.wantNode {
				t.Fatalf("NodeOptions = %v, want %v", prof.NodeOptions, tc.wantNode)
			}
			if prof.AsarIntegrity != tc.wantAsar {
				t.Fatalf("AsarIntegrity = %v, want %v", prof.AsarIntegrity, tc.wantAsar)
			}
			if prof.WasmTrapHandlers != tc.wantWasm {
				t.Fatalf("WasmTrapHandlers = %v, want %v", prof.WasmTrapHandlers, tc.wantWasm)
			}
		})
	}
}

func TestCompareVersion(t *testing.T) {
	if CompareVersion("app-1.0.9273", "app-1.0.9272") <= 0 {
		t.Fatalf("expected app-1.0.9273 > app-1.0.9272")
	}
	if CompareVersion("app-1.0.1000", "app-1.0.999") <= 0 {
		t.Fatalf("expected app-1.0.1000 > app-1.0.999")
	}
	if CompareVersion("Zalo-26.11.10", "Zalo-26.9.2") <= 0 {
		t.Fatalf("expected Zalo-26.11.10 > Zalo-26.9.2")
	}
}

func TestFuseValidationAndMultipleCandidates(t *testing.T) {
	data := append(bytes.Clone(fuseSentinel), 1, 0)
	data = append(data, fuseSentinel...)
	data = append(data, 1, 6, 'r', 'i', '?', '0', '1', '1')
	f, ok := scanRangeForFuses(bytes.NewReader(data), int64(len(data)), make([]byte, 256))
	if !ok || f.RunAsNode != target.FuseRemoved || f.CookieEncryption != target.FuseInherit || f.NodeOptions != target.FuseUnknown || f.AsarIntegrity != target.FuseEnabled {
		t.Fatal(f)
	}
	if _, ok := decodeFuseWire(nil); ok {
		t.Fatal("truncated wire")
	}
	if _, ok := scanRangeForFuses(bytes.NewReader(data), int64(len(data)), make([]byte, 31)); ok {
		t.Fatal("undersized buffer")
	}
	if ValidatePatchTarget(target.App{}) == nil || ValidatePatchTarget(target.App{HasUnpackedApp: true, Fuses: target.FuseProfile{Present: true, OnlyLoadAppFromAsar: target.FuseEnabled}}) == nil {
		t.Fatal("unsafe patch")
	}
	if CompareVersion("v2", "v10") >= 0 || CompareVersion("old", "new") <= 0 || CompareVersion("2", "2") != 0 {
		t.Fatal("version ordering")
	}
	if len(appendDataRange(nil, ".data", 1, 1<<62, 1024)) != 0 {
		t.Fatal("out of bounds")
	}
}
