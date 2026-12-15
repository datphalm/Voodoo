package journal

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"voodoo/internal/target"
)

const (
	logName  = "journal.jsonl"
	keyName  = "journal.key"
	nextName = "journal.next"
	maxFrame = 2 << 20
	maxLog   = 32 << 20
)

func Default() WALStore { return WALStore{Dir: filepath.Join(target.DataDir(), "journal")} }

type frame struct {
	Entry json.RawMessage `json:"entry"`
	CRC   uint32          `json:"crc32"`
	MAC   []byte          `json:"mac"`
}

type dirLockEntry struct {
	sem  chan struct{}
	refs int
}

var (
	dirLocksMu sync.Mutex
	dirLocks   = make(map[string]*dirLockEntry)
)

func lockDir(ctx context.Context, dir string) (func(), error) {
	key := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(key); err == nil {
		key = resolved
	}
	dirLocksMu.Lock()
	e := dirLocks[key]
	if e == nil {
		e = &dirLockEntry{sem: make(chan struct{}, 1)}
		dirLocks[key] = e
	}
	e.refs++
	dirLocksMu.Unlock()

	releaseRef := func() {
		dirLocksMu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(dirLocks, key)
		}
		dirLocksMu.Unlock()
	}

	select {
	case e.sem <- struct{}{}:
		return func() {
			<-e.sem
			releaseRef()
		}, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}

type ledger struct {
	root     *os.Root
	key, log *os.File
	mac      hash.Hash
	digest   [sha256.Size]byte
	size     int64
	unlock   func()
}

func (l *ledger) close() {
	if l.log != nil {
		l.log.Close()
	}
	if l.key != nil {
		l.key.Close()
	}
	if l.root != nil {
		l.root.Close()
	}
	if l.unlock != nil {
		l.unlock()
		l.unlock = nil
	}
}

// Windows flushes file metadata with FlushFileBuffers. Unix needs a second
// fsync on the parent directory to persist a rename or unlink.
func (l *ledger) syncMetadata() error {
	if runtime.GOOS == "windows" {
		return l.log.Sync()
	}
	dir, err := l.root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func privateFile(root *os.Root, name string, readOnly bool) (*os.File, error) {
	for attempt := range 8 {
		st, err := root.Lstat(name)
		if err == nil {
			if !st.Mode().IsRegular() {
				return nil, fmt.Errorf("journal: unsafe file %q", name)
			}
			flags := os.O_RDWR
			if readOnly {
				flags = os.O_RDONLY
			}
			f, err := root.OpenFile(name, flags, 0600)
			if err == nil {
				if err = checkPrivate(f); err != nil {
					f.Close()
					return nil, err
				}
				return f, nil
			}
			if errors.Is(err, os.ErrNotExist) && attempt < 7 {
				continue
			}
			return nil, err
		}
		if readOnly || !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			if err = checkPrivate(f); err != nil {
				f.Close()
				return nil, err
			}
			return f, nil
		}
		if (errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist)) && attempt < 7 {
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("journal: could not open private file %q", name)
}

func (l *ledger) loadOrCreateKey(readOnly bool) ([]byte, error) {
	var buf [sha256.Size + 1]byte
	key := buf[:sha256.Size]
	n, err := l.key.ReadAt(buf[:], 0)
	if err != io.EOF || n > len(key) || n < len(key) && (readOnly || l.size != 0) {
		return nil, errors.New("journal: missing or invalid authentication key")
	}
	if n < len(key) {
		rand.Read(key)
		if _, err = l.key.WriteAt(key, 0); err != nil {
			return nil, err
		}
		if err = l.key.Sync(); err != nil {
			return nil, err
		}
	}
	return key, nil
}

func (s WALStore) open(ctx context.Context) (*ledger, error) {
	return s.openLedger(ctx, false)
}

func (s WALStore) openLedger(ctx context.Context, readOnly bool) (*ledger, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !readOnly {
		if err := os.MkdirAll(s.Dir, 0700); err != nil {
			return nil, err
		}
	}
	unlock, err := lockDir(ctx, s.Dir)
	if err != nil {
		return nil, err
	}
	l := &ledger{unlock: unlock}
	success := false
	defer func() {
		if !success {
			l.close()
		}
	}()
	info, err := os.Lstat(s.Dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !privateDir(info) {
		return nil, errors.New("journal: directory must be private and not a link")
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	l.root = root
	// The key file stays in place across WAL rotations and serializes all writers.
	l.key, err = privateFile(root, keyName, readOnly)
	if err != nil {
		if readOnly && errors.Is(err, os.ErrNotExist) {
			if _, logErr := root.Lstat(logName); !errors.Is(logErr, os.ErrNotExist) {
				return nil, errors.New("journal: missing authentication key")
			}
		}
		return nil, err
	}
	for delay := time.Millisecond; ; delay = min(delay*2, 50*time.Millisecond) {
		locked, err := tryLock(l.key)
		if err != nil {
			return nil, err
		}
		if locked {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	l.log, err = privateFile(root, logName, readOnly)
	if err != nil {
		if readOnly && errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("journal: missing WAL")
		}
		return nil, err
	}
	st, err := l.log.Stat()
	if err != nil {
		return nil, err
	}
	l.size = st.Size()
	if l.size > maxLog {
		return nil, errors.New("journal: WAL exceeds size limit")
	}
	key, err := l.loadOrCreateKey(readOnly)
	if err != nil {
		return nil, err
	}
	if l.size == 0 && !readOnly {
		if err = l.syncMetadata(); err != nil {
			return nil, err
		}
	}
	l.mac = hmac.New(sha256.New, key)
	success = true
	return l, nil
}

func validID(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

func validEntry(e WALEntry) bool {
	return validID(e.Resource.ID, 256) && (e.Kind == Release || e.Kind == Claim && validID(e.Resource.Kind, 64))
}

func (l *ledger) signature(data []byte) []byte {
	l.mac.Reset()
	l.mac.Write(data)
	return l.mac.Sum(l.digest[:0])
}

func (l *ledger) encode(e WALEntry) ([]byte, error) {
	if !validEntry(e) || len(e.Resource.Receipt) > maxFrame {
		return nil, errors.New("journal: invalid record")
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	// Embed the exact signed bytes without a second JSON escape/validation pass.
	b := append(make([]byte, 0, len(payload)+96), `{"entry":`...)
	b = append(b, payload...)
	b = append(b, `,"crc32":`...)
	b = strconv.AppendUint(b, uint64(crc32.ChecksumIEEE(payload)), 10)
	b = append(b, `,"mac":"`...)
	b = base64.StdEncoding.AppendEncode(b, l.signature(payload))
	b = append(b, '"', '}', '\n')
	if len(b) > maxFrame {
		return nil, errors.New("journal: record exceeds size limit")
	}
	return b, nil
}

func (l *ledger) decode(line []byte) (WALEntry, bool, error) {
	var f frame
	if len(line) > maxFrame || json.Unmarshal(line, &f) != nil || crc32.ChecksumIEEE(f.Entry) != f.CRC || len(f.Entry) == 0 {
		return WALEntry{}, false, nil
	}
	// A CRC guards torn writes. It cannot authorize cleanup of a PID or file.
	if !hmac.Equal(f.MAC, l.signature(f.Entry)) {
		return WALEntry{}, false, errors.New("journal: record authentication failed")
	}
	var e WALEntry
	ok := json.Unmarshal(f.Entry, &e) == nil && validEntry(e)
	return e, ok, nil
}

func (l *ledger) read(ctx context.Context, src io.Reader) ([]WALEntry, int, error) {
	r := bufio.NewReaderSize(src, 16<<10)
	ids := make(map[string]int)
	var pending []WALEntry
	var spill []byte
	corrupt := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, corrupt, err
		}
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if len(spill) <= maxFrame {
				spill = append(spill, line...)
			}
			continue
		}
		if err != nil && err != io.EOF {
			return nil, corrupt, err
		}
		if len(spill) != 0 {
			line = append(spill, line...)
			spill = spill[:0]
		}
		if len(line) == 0 {
			break
		}
		e, ok, err := l.decode(line)
		if err != nil {
			return nil, corrupt, err
		}
		if !ok {
			corrupt++
			continue
		}
		id := e.Resource.ID
		if old, found := ids[id]; found {
			pending[old] = WALEntry{}
			delete(ids, id)
		}
		if e.Kind == Claim {
			// Reclaim holes before growing a mostly empty slice. Moving
			// only when the holes outnumber live claims keeps the work
			// amortized linear, including releases in FIFO order.
			if len(pending) == cap(pending) && len(pending) > 2*len(ids) {
				pending = liveClaims(pending)
				for i := range pending {
					ids[pending[i].Resource.ID] = i
				}
			}
			ids[id] = len(pending)
			pending = append(pending, e)
		}
	}
	return liveClaims(pending), corrupt, nil
}

func liveClaims(entries []WALEntry) []WALEntry {
	return slices.DeleteFunc(entries, func(e WALEntry) bool { return e.Kind != Claim })
}

func (l *ledger) pending(ctx context.Context) ([]WALEntry, int, error) {
	return l.read(ctx, io.NewSectionReader(l.log, 0, l.size))
}

func (l *ledger) rotate(entries []WALEntry) error {
	// A left-over next file was never committed. The current log remains authoritative.
	next, err := privateFile(l.root, nextName, false)
	if err != nil {
		return err
	}
	defer func() {
		if next != nil {
			next.Close()
			l.root.Remove(nextName)
		}
	}()
	if err = next.Truncate(0); err != nil {
		return err
	}
	var size int64
	for _, e := range entries {
		if e.Kind != Claim {
			continue
		}
		line, err := l.encode(e)
		if err != nil {
			return err
		}
		size += int64(len(line))
		if size > maxLog {
			return errors.New("journal: active claims exceed WAL capacity")
		}
		if _, err = next.Write(line); err != nil {
			return err
		}
	}
	if err = next.Sync(); err != nil {
		return err
	}
	if err = next.Close(); err != nil {
		return err
	}
	if err = l.log.Close(); err != nil {
		return err
	}
	if err = l.root.Rename(nextName, logName); err != nil {
		return err
	}
	next = nil
	l.size = size
	l.log, err = l.root.OpenFile(logName, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return l.syncMetadata()
}

func (l *ledger) append(ctx context.Context, e WALEntry) error {
	line, err := l.encode(e)
	if err != nil {
		return err
	}
	if l.size > 0 {
		var last [1]byte
		if _, err = l.log.ReadAt(last[:], l.size-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			// Never join the next claim to a torn tail.
			line = append([]byte{'\n'}, line...)
		}
	}
	if l.size+int64(len(line)) > maxLog {
		pending, _, err := l.pending(ctx)
		if err != nil {
			return err
		}
		pending = slices.DeleteFunc(pending, func(old WALEntry) bool { return old.Resource.ID == e.Resource.ID })
		if e.Kind == Claim {
			pending = append(pending, e)
		}
		return l.rotate(pending)
	}
	if _, err = l.log.WriteAt(line, l.size); err != nil {
		return err
	}
	l.size += int64(len(line))
	return l.log.Sync()
}

func (s WALStore) append(ctx context.Context, kind WALRecordKind, c ResourceClaim) error {
	l, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer l.close()
	return l.append(ctx, WALEntry{time.Now().UTC(), kind, c})
}

// Claim commits a caller-defined receipt before mutation. IDs identify one
// resource for its whole lifetime; repeating a claim updates that receipt.
func (s WALStore) Claim(ctx context.Context, c ResourceClaim) error {
	if processKind(c.Kind) || fileKind(c.Kind) {
		return errors.New("journal: use TrackProcess or TrackFile for owned resources")
	}
	return s.append(ctx, Claim, c)
}

func (s WALStore) Release(ctx context.Context, id string) error {
	return s.append(ctx, Release, ResourceClaim{ID: id})
}

// LockPatches serializes offline installation changes across CLI processes.
// The WAL lock alone covers individual records, not the file replacements
// between them. Close the returned handle after publishing or rolling back.
func (s WALStore) LockPatches(ctx context.Context) (*os.File, error) {
	l, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer l.close()
	return l.lockPatches()
}

func (l *ledger) lockPatches() (*os.File, error) {
	f, err := privateFile(l.root, "journal.patches", false)
	if err != nil {
		return nil, err
	}
	// Never wait while holding the WAL. A patch writer needs it to commit.
	locked, err := tryLock(f)
	if !locked {
		f.Close()
		if err == nil {
			err = errors.New("journal: installation change in progress")
		}
		return nil, err
	}
	return f, nil
}

// Verify checks a stable snapshot without creating, repairing or replaying
// anything. An unused store returns an error matching os.ErrNotExist. A store
// with only one of the log/key pair is incomplete, not unused.
func (s WALStore) Verify(ctx context.Context) error {
	l, err := s.openLedger(ctx, true)
	if err != nil {
		return err
	}
	defer l.close()
	_, corrupt, err := l.pending(ctx)
	if err != nil {
		return err
	}
	if corrupt != 0 {
		return fmt.Errorf("journal: %d corrupt record(s)", corrupt)
	}
	return nil
}

func (s WALStore) Pending(ctx context.Context) ([]ResourceClaim, error) {
	l, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer l.close()
	entries, _, err := l.pending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ResourceClaim, len(entries))
	for i, e := range entries {
		out[i] = e.Resource
	}
	return out, nil
}

// Recover holds the writer lock while restoring claims newest first. Restore
// must be idempotent and must not re-enter the same WAL.
func (s WALStore) Recover(ctx context.Context) (RecoveryReport, error) {
	var report RecoveryReport
	l, err := s.open(ctx)
	if err != nil {
		return report, err
	}
	defer l.close()
	entries, corrupt, err := l.pending(ctx)
	report.Corrupt = corrupt
	if err != nil || l.size == 0 {
		return report, err
	}
	if slices.ContainsFunc(entries, func(e WALEntry) bool { return e.Resource.Kind == "asar" }) {
		lock, err := l.lockPatches()
		if err != nil {
			return report, err
		}
		defer lock.Close()
	}
	// An orphaned driver may be running its own EOF rollback, and a keeper
	// may still install scripts. Stop both before replaying their receipts.
	for _, entry := range slices.Backward(entries) {
		if c := entry.Resource; c.Kind == "driver" || c.Kind == "keeper" {
			if err := stopProcess(ctx, c); err != nil {
				report.Failed = map[string]string{c.ID: err.Error()}
				return report, fmt.Errorf("journal: stop %s %s: %w", c.Kind, c.ID, err)
			}
		}
	}
	var failures []error
	for i := len(entries) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return report, errors.Join(err, errors.Join(failures...))
		}
		c := entries[i].Resource
		switch {
		case c.Kind == "driver" || c.Kind == "keeper":
			err = nil
		case processKind(c.Kind):
			err = stopProcess(ctx, c)
		case fileKind(c.Kind):
			err = l.removeFile(c)
		case s.Restore != nil:
			c.Receipt = slices.Clone(c.Receipt)
			err = s.Restore(ctx, c)
		default:
			err = fmt.Errorf("no restore handler for %q", c.Kind)
		}
		if err != nil {
			if report.Failed == nil {
				report.Failed = make(map[string]string)
			}
			report.Failed[c.ID] = err.Error()
			failures = append(failures, fmt.Errorf("journal: restore %s: %w", c.ID, err))
			continue
		}
		entries[i] = WALEntry{time.Now().UTC(), Release, ResourceClaim{ID: c.ID}}
		if err = l.append(ctx, entries[i]); err != nil {
			return report, errors.Join(err, errors.Join(failures...))
		}
		report.Recovered = append(report.Recovered, c.ID)
	}
	return report, errors.Join(l.rotate(entries), errors.Join(failures...))
}
