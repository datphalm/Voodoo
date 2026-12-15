//go:build voodoo_stress

package journal

import (
	"bytes"
	"strconv"
	"testing"
	"time"
)

// Keep one persistent claim and up to three rolling claims. The oldest
// rolling claim is released first, so trimming only a released tail cannot
// hide holes. Finish by updating the original ID and moving it to the end.
func churnLedger(t testing.TB) *ledger {
	t.Helper()
	l, err := (WALStore{Dir: t.TempDir()}).open(t.Context())
	must(t, err)
	t.Cleanup(l.close)
	add := func(kind WALRecordKind, c ResourceClaim) {
		must(t, l.append(t.Context(), WALEntry{At: time.Now().UTC(), Kind: kind, Resource: c}))
	}
	add(Claim, claim("base"))
	for i := range 1100 {
		add(Claim, claim(strconv.Itoa(i)))
		if i >= 2 {
			add(Release, ResourceClaim{ID: strconv.Itoa(i - 2)})
		}
	}
	revised := claim("base")
	revised.Receipt = []byte(`{"old":"after","set":"latest"}`)
	add(Claim, revised)
	return l
}

func TestFaultJournalChurn(t *testing.T) {
	l := churnLedger(t)
	pending, corrupt, err := l.pending(t.Context())
	must(t, err)
	if corrupt != 0 || len(pending) != 3 {
		t.Fatalf("pending=%d corrupt=%d", len(pending), corrupt)
	}
	for i, id := range []string{"1098", "1099", "base"} {
		if pending[i].Resource.ID != id {
			t.Fatalf("position %d: got %q, want %q", i, pending[i].Resource.ID, id)
		}
	}
	if !bytes.Equal(pending[2].Resource.Receipt, []byte(`{"old":"after","set":"latest"}`)) {
		t.Fatal("lost replacement receipt")
	}
	// The result should scale with the high water mark (four live claims),
	// even after many interleaved claim and release records.
	t.Logf("signed WAL bytes=%d live=%d capacity=%d", l.size, len(pending), cap(pending))
	if cap(pending) > 4*4 {
		t.Fatalf("pending storage grew with released claim history: capacity %d for at most four live entries", cap(pending))
	}
}

func BenchmarkJournalChurn(b *testing.B) {
	l := churnLedger(b)
	ctx := b.Context()
	b.ReportAllocs()
	b.SetBytes(l.size)
	for b.Loop() {
		pending, corrupt, err := l.pending(ctx)
		if err != nil || corrupt != 0 || len(pending) != 3 {
			b.Fatalf("pending=%d corrupt=%d err=%v", len(pending), corrupt, err)
		}
	}
}
