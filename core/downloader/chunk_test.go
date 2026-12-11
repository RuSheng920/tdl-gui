// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package downloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// --- test doubles ---------------------------------------------------------

// memWriterAt is a minimal in-memory io.WriterAt.
type memWriterAt struct {
	mu  sync.Mutex
	buf []byte
}

func newMemWriterAt(size int64) *memWriterAt {
	return &memWriterAt{buf: make([]byte, size)}
}

func (m *memWriterAt) WriteAt(p []byte, off int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if off < 0 || off > int64(len(m.buf)) {
		return 0, io.ErrShortWrite
	}

	return copy(m.buf[off:], p), nil
}

func (m *memWriterAt) bytes() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]byte(nil), m.buf...)
}

type fakeFile struct {
	loc  tg.InputFileLocationClass
	size int64
	dc   int
}

func (f *fakeFile) Location() tg.InputFileLocationClass { return f.loc }
func (f *fakeFile) Size() int64                         { return f.size }
func (f *fakeFile) DC() int                             { return f.dc }

type fakeElem struct {
	name string
	file *fakeFile
	to   io.WriterAt
}

func (e *fakeElem) File() File      { return e.file }
func (e *fakeElem) To() io.WriterAt { return e.to }
func (e *fakeElem) AsTakeout() bool { return false }
func (e *fakeElem) Name() string    { return e.name }

// resumableElem adds downloader.Resumer to fakeElem.
type resumableElem struct {
	*fakeElem
	resume int64
}

func (e *resumableElem) ResumeOffset() int64 { return e.resume }

// refreshableElem adds downloader.Refresher to fakeElem.
type refreshableElem struct {
	*fakeElem
	oldLoc tg.InputFileLocationClass
	newLoc tg.InputFileLocationClass

	mu    sync.Mutex
	calls int
}

func (e *refreshableElem) Refresh(context.Context) (tg.InputFileLocationClass, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.calls++
	return e.newLoc, nil
}

func (e *refreshableElem) refreshCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.calls
}

type fetchFunc func(ctx context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error)

func (f fetchFunc) UploadGetFile(ctx context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
	return f(ctx, req)
}

type nopProgress struct{}

func (nopProgress) OnAdd(Elem)                     {}
func (nopProgress) OnDownload(Elem, ProgressState) {}
func (nopProgress) OnDone(Elem, error)             {}

type fakeIter struct {
	elems []Elem
	i     int
	err   error
}

func (f *fakeIter) Next(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if f.i >= len(f.elems) {
		return false
	}

	f.i++
	return true
}

func (f *fakeIter) Value() Elem { return f.elems[f.i-1] }
func (f *fakeIter) Err() error  { return f.err }

type fakePool struct {
	client *tg.Client
}

func (p fakePool) Client(context.Context, int) *tg.Client  { return p.client }
func (p fakePool) Takeout(context.Context, int) *tg.Client { return p.client }
func (p fakePool) Default(context.Context) *tg.Client      { return p.client }
func (p fakePool) Close() error                            { return nil }

type invokerFunc func(ctx context.Context, input bin.Encoder, output bin.Decoder) error

func (f invokerFunc) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	return f(ctx, input, output)
}

// --- helpers --------------------------------------------------------------

func testData(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*31 + i/251)
	}

	return b
}

func testDownloader() *Downloader {
	d := &Downloader{opts: Options{ChunkTimeout: 5 * time.Second}}
	// Keep retries fast: the real 500ms base would make failure tests slow.
	d.retryBackoffBase = time.Millisecond

	return d
}

// encodeUploadFile answers an upload.getFile RPC with the given payload.
func encodeUploadFile(output bin.Decoder, data []byte) error {
	buf := &bin.Buffer{}
	if err := (&tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: data}).Encode(buf); err != nil {
		return err
	}

	return output.Decode(buf)
}

// serveUploadFile slices src like Telegram would, returning an empty chunk past
// the end of the file (the legacy downloader uses that as EOF).
func serveUploadFile(req *tg.UploadGetFileRequest, src []byte, output bin.Decoder) error {
	off := req.Offset
	if off >= int64(len(src)) {
		return encodeUploadFile(output, nil)
	}

	end := min(off+int64(req.Limit), int64(len(src)))

	return encodeUploadFile(output, src[off:end])
}

// uploadFileInvoker serves upload.getFile from src, letting fail intercept.
func uploadFileInvoker(src []byte, fail func(req *tg.UploadGetFileRequest) error) invokerFunc {
	return func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		req, ok := input.(*tg.UploadGetFileRequest)
		if !ok {
			return errors.New("unexpected request type")
		}

		if fail != nil {
			if err := fail(req); err != nil {
				return err
			}
		}

		return serveUploadFile(req, src, output)
	}
}

// --- tests ----------------------------------------------------------------

func TestDownloadRangeFull(t *testing.T) {
	const size = 2*MaxPartSize + MaxPartSize/2 // 2.5 MiB, 3 chunks

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "full.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	var (
		mu      sync.Mutex
		offsets = map[int64]int{}
		precise bool
		cdn     bool
	)

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		mu.Lock()
		offsets[req.Offset]++
		precise, cdn = req.Precise, req.CDNSupported
		mu.Unlock()

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	if err := d.downloadRange(context.Background(), f, elem, 0, size, 2, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}

	for _, off := range []int64{0, MaxPartSize, 2 * MaxPartSize} {
		if offsets[off] != 1 {
			t.Fatalf("offset %d requested %d times, want 1 (all: %v)", off, offsets[off], offsets)
		}
	}
	if len(offsets) != 3 {
		t.Fatalf("unexpected offsets requested: %v", offsets)
	}
	if !precise {
		t.Fatal("request must set Precise")
	}
	if cdn {
		t.Fatal("request must not support CDN")
	}
	if got := wa.Downloaded(); got != size {
		t.Fatalf("Downloaded() = %d, want %d", got, size)
	}
}

func TestDownloadRangeResume(t *testing.T) {
	const (
		size   = 2*MaxPartSize + MaxPartSize/2
		resume = MaxPartSize
	)

	src := testData(size)
	w := newMemWriterAt(size)
	copy(w.buf, src[:resume])

	elem := &fakeElem{
		name: "resume.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	var (
		mu       sync.Mutex
		minOff   int64 = size
		requests int
	)

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		mu.Lock()
		requests++
		minOff = min(minOff, req.Offset)
		mu.Unlock()

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, resume)

	if err := d.downloadRange(context.Background(), f, elem, resume, size, 2, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
	if minOff < resume {
		t.Fatalf("requested offset %d below resume offset %d", minOff, resume)
	}
	if requests != 2 {
		t.Fatalf("made %d requests, want 2 (only the missing chunks)", requests)
	}
	if got := wa.Downloaded(); got != size {
		t.Fatalf("Downloaded() = %d, want %d", got, size)
	}
}

func TestFetchChunkRetriesTransientNetworkError(t *testing.T) {
	const size = 2 * MaxPartSize

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "flaky.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	var (
		mu       sync.Mutex
		attempts int
	)

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		if req.Offset == MaxPartSize {
			mu.Lock()
			attempts++
			n := attempts
			mu.Unlock()

			if n <= 2 {
				// What a dropped Windows/TUN connection looks like.
				return nil, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
			}
		}

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	if err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
	if attempts != 3 {
		t.Fatalf("made %d attempts on the flaky offset, want 3", attempts)
	}
}

func TestDownloadRangePermanentFailureKeepsWrittenBytes(t *testing.T) {
	const size = 2 * MaxPartSize

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "perm.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		if req.Offset >= MaxPartSize {
			return nil, errors.New("FILE_PART_SIZE_INVALID: permanent")
		}

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "FILE_PART_SIZE_INVALID") {
		t.Fatalf("unexpected error: %v", err)
	}

	// The already fetched chunk must survive, so a resume can continue from it.
	got := w.bytes()
	if !bytes.Equal(got[:MaxPartSize], src[:MaxPartSize]) {
		t.Fatal("bytes written before the failure were lost")
	}
	if !bytes.Equal(got[MaxPartSize:], make([]byte, MaxPartSize)) {
		t.Fatal("failed chunk must not be partially written")
	}
}

func TestFetchChunkShortChunkRetried(t *testing.T) {
	const size = 2 * MaxPartSize

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "short.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	var (
		mu       sync.Mutex
		attempts int
	)

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		if req.Offset == MaxPartSize {
			mu.Lock()
			attempts++
			n := attempts
			mu.Unlock()

			if n == 1 {
				return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit-1)}, nil
			}
		}

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	if err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
	if attempts != 2 {
		t.Fatalf("made %d attempts, want 2", attempts)
	}
}

func TestFetchChunkAlwaysShortFails(t *testing.T) {
	const size = 1000

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "always-short.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		need := min(req.Limit, size-int(req.Offset))
		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, need-1)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "short chunk") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDownloadRangeCanceledContext(t *testing.T) {
	const size = 2 * MaxPartSize

	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "canceled.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	called := false
	f := fetchFunc(func(_ context.Context, _ *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		called = true
		return nil, errors.New("must not be called")
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	err := d.downloadRange(ctx, f, elem, 0, size, 2, wa)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if called {
		t.Fatal("fetcher must not be called with a canceled context")
	}
}

func TestFetchChunkRefreshesFileReference(t *testing.T) {
	const size = 2*MaxPartSize + MaxPartSize/2

	src := testData(size)
	w := newMemWriterAt(size)

	oldLoc := &tg.InputFileLocation{LocalID: 1}
	newLoc := &tg.InputFileLocation{LocalID: 2}

	elem := &refreshableElem{
		fakeElem: &fakeElem{
			name: "refresh.bin",
			file: &fakeFile{loc: oldLoc, size: size},
			to:   w,
		},
		oldLoc: oldLoc,
		newLoc: newLoc,
	}

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		if req.Location == oldLoc {
			return nil, tgerr.New(400, tg.ErrFileReferenceExpired)
		}

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	if err := d.downloadRange(context.Background(), f, elem, 0, size, 2, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}

	// Generation dedup collapses concurrent refreshes into one call.
	if calls := elem.refreshCalls(); calls < 1 || calls > 2 {
		t.Fatalf("Refresh called %d times, want 1..2", calls)
	}
}

func TestDownloadAggregatesFailures(t *testing.T) {
	const size = 3 * MaxPartSize

	src := testData(size)

	badLoc := &tg.InputFileLocation{LocalID: 2}
	goodLoc := &tg.InputFileLocation{LocalID: 1}

	badW := newMemWriterAt(size)
	goodW := newMemWriterAt(size)
	copy(goodW.buf, src[:MaxPartSize]) // pretend a previous run got the first chunk

	badElem := &fakeElem{
		name: "bad.bin",
		file: &fakeFile{loc: badLoc, size: size},
		to:   badW,
	}
	goodElem := &resumableElem{
		fakeElem: &fakeElem{
			name: "good.bin",
			file: &fakeFile{loc: goodLoc, size: size},
			to:   goodW,
		},
		resume: MaxPartSize,
	}

	inv := uploadFileInvoker(src, func(req *tg.UploadGetFileRequest) error {
		if req.Location == badLoc {
			return tgerr.New(400, "FILE_ID_INVALID")
		}

		return nil
	})

	d := New(Options{
		Pool:         fakePool{client: tg.NewClient(inv)},
		Threads:      2,
		Iter:         &fakeIter{elems: []Elem{badElem, goodElem}},
		Progress:     nopProgress{},
		ChunkTimeout: 5 * time.Second,
	})
	d.retryBackoffBase = time.Millisecond

	err := d.Download(context.Background(), 2)
	if err == nil {
		t.Fatal("expected an aggregated error")
	}
	if !strings.Contains(err.Error(), "1 file(s) failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), "bad.bin") {
		t.Fatalf("error must name the failed file: %v", err)
	}

	// The healthy file must still be complete, including the resumed part.
	if got := goodW.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("good file incomplete: %d/%d bytes", len(got), size)
	}
}

func TestDownloadUnknownSizeUsesLegacyPath(t *testing.T) {
	const size = 2*MaxPartSize + MaxPartSize/2

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "unknown-size.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: 0},
		to:   w,
	}

	d := New(Options{
		Pool:         fakePool{client: tg.NewClient(uploadFileInvoker(src, nil))},
		Threads:      2,
		Iter:         &fakeIter{elems: []Elem{elem}},
		Progress:     nopProgress{},
		ChunkTimeout: 5 * time.Second,
	})
	d.retryBackoffBase = time.Millisecond

	if err := d.Download(context.Background(), 1); err != nil {
		t.Fatalf("Download: %v", err)
	}

	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
}

func TestChunkTimeoutHonored(t *testing.T) {
	const size = MaxPartSize

	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "hang.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	// Never answers: only the per-attempt timeout can unblock the worker.
	f := fetchFunc(func(ctx context.Context, _ *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})

	d := &Downloader{opts: Options{ChunkTimeout: 20 * time.Millisecond}}
	d.retryBackoffBase = time.Millisecond

	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

	start := time.Now()
	err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want a deadline error", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("took %s, ChunkTimeout was not honored", elapsed)
	}
}

// sliceChunk returns at most limit bytes at off, clamped to the source length.
// The engine rounds the request limit up to a multiple of 4096, so a fake
// server must tolerate requests that reach past the end of the file.
func sliceChunk(src []byte, off int64, limit int) []byte {
	if off >= int64(len(src)) {
		return nil
	}
	end := off + int64(limit)
	if end > int64(len(src)) {
		end = int64(len(src))
	}
	return src[off:end]
}

// TestDownloadRangeAlignsChunkRequests pins the 4096-byte granularity Telegram
// requires: an unaligned offset/limit makes upload.getFile fail with
// LIMIT_INVALID, which used to break every file whose size was not a multiple
// of 4096.
func TestDownloadRangeAlignsChunkRequests(t *testing.T) {
	const size = 3*MaxPartSize + 12345

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "align.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	var mu sync.Mutex
	var bad []string
	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		mu.Lock()
		if req.Limit%uploadLimitAlign != 0 || req.Offset%uploadLimitAlign != 0 {
			bad = append(bad, fmt.Sprintf("offset=%d limit=%d", req.Offset, req.Limit))
		}
		mu.Unlock()

		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)
	if err := d.downloadRange(context.Background(), f, elem, 0, size, 4, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}
	if len(bad) > 0 {
		t.Fatalf("unaligned requests: %v", bad)
	}
	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
}

// TestDownloadRangeTinyFile covers files smaller than one 4096-byte block,
// where the rounded-up request is larger than the file itself.
func TestDownloadRangeTinyFile(t *testing.T) {
	const size = 1000

	src := testData(size)
	w := newMemWriterAt(size)
	elem := &fakeElem{
		name: "tiny.bin",
		file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
		to:   w,
	}

	f := fetchFunc(func(_ context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error) {
		return &tg.UploadFile{Bytes: sliceChunk(src, req.Offset, req.Limit)}, nil
	})

	d := testDownloader()
	wa := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)
	if err := d.downloadRange(context.Background(), f, elem, 0, size, 1, wa); err != nil {
		t.Fatalf("downloadRange: %v", err)
	}
	if got := w.bytes(); !bytes.Equal(got, src) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(src))
	}
}

// TestLocStateRefreshDedupsConcurrentWorkers pins the dedup contract that
// TestFetchChunkRefreshesFileReference cannot: that test accepts 1..2 refresh
// calls, so it still passes if the generation check is deleted entirely.
//
// Two workers observe the same generation, both hit FILE_REFERENCE_EXPIRED, and
// both call ls.refresh. Only the worker whose generation is still current may
// reach Refresh; the other must return immediately and retry with the newer
// location.
func TestLocStateRefreshDedupsConcurrentWorkers(t *testing.T) {
	oldLoc := &tg.InputFileLocation{LocalID: 1}
	newLoc := &tg.InputFileLocation{LocalID: 2}

	elem := &refreshableElem{
		fakeElem: &fakeElem{
			name: "dedup.bin",
			file: &fakeFile{loc: oldLoc, size: 2 * MaxPartSize},
			to:   newMemWriterAt(2 * MaxPartSize),
		},
		oldLoc: oldLoc,
		newLoc: newLoc,
	}

	ls := newLocState(oldLoc)

	// Both workers read the same generation before either refreshes.
	_, gen := ls.get()

	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
	)
	wg.Add(2)

	for range 2 {
		go func() {
			defer wg.Done()
			<-start
			if err := ls.refresh(context.Background(), elem, gen); err != nil {
				t.Errorf("refresh: %v", err)
			}
		}()
	}

	close(start)
	wg.Wait()

	if calls := elem.refreshCalls(); calls != 1 {
		t.Fatalf("Refresh called %d times, want exactly 1: concurrent refreshes must collapse", calls)
	}

	loc, newGen := ls.get()
	if loc != newLoc {
		t.Fatalf("location = %v, want the refreshed one", loc)
	}
	if newGen != gen+1 {
		t.Fatalf("generation = %d, want %d: exactly one refresh may bump it", newGen, gen+1)
	}

	// A worker that still holds the stale generation is a no-op and must not
	// reach Refresh a second time.
	if err := ls.refresh(context.Background(), elem, gen); err != nil {
		t.Fatalf("stale refresh: %v", err)
	}
	if calls := elem.refreshCalls(); calls != 1 {
		t.Fatalf("Refresh called %d times after a stale refresh, want 1", calls)
	}
}

// TestLocStateRefreshPropagatesError keeps the dedup path honest: a failing
// Refresh must surface, and must not advance the generation.
func TestLocStateRefreshPropagatesError(t *testing.T) {
	oldLoc := &tg.InputFileLocation{LocalID: 1}
	boom := errors.New("refresh failed")

	elem := &failingRefresher{
		fakeElem: &fakeElem{
			name: "fail.bin",
			file: &fakeFile{loc: oldLoc, size: MaxPartSize},
			to:   newMemWriterAt(MaxPartSize),
		},
		err: boom,
	}

	ls := newLocState(oldLoc)
	_, gen := ls.get()

	if err := ls.refresh(context.Background(), elem, gen); err == nil {
		t.Fatal("refresh returned nil for a failing Refresher")
	}

	if _, gotGen := ls.get(); gotGen != gen {
		t.Fatalf("generation = %d, want %d: a failed refresh must not bump it", gotGen, gen)
	}
}

type failingRefresher struct {
	*fakeElem
	err error
}

func (e *failingRefresher) Refresh(context.Context) (tg.InputFileLocationClass, error) {
	return nil, e.err
}

// guiProgress stands for a Progress injected by the GUI: it reports bytes to
// an event bus and has no terminal bar to render.
type guiProgress struct {
	nopProgress
}

func (guiProgress) NoTerminalProgressBar() bool { return true }

// TestWriteAtSkipsRenderDelayWithoutTerminalBar pins both halves of the render
// delay fix: the sleep must fire on the chunk that completes the file (not
// whenever a chunk is shorter than partSize), and it must not fire at all for a
// Progress that has no terminal bar.
func TestWriteAtSkipsRenderDelayWithoutTerminalBar(t *testing.T) {
	const size = int64(3 * MaxPartSize) // three full chunks

	newElem := func() *fakeElem {
		return &fakeElem{
			name: "delay.bin",
			file: &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: size},
			to:   newMemWriterAt(size),
		}
	}

	// A chunk in the middle of the file is shorter than partSize when the last
	// one is partial; with three full chunks only the last one completes it.
	writeChunks := func(w *writeAt, elem *fakeElem) {
		t.Helper()

		for off := int64(0); off < size; off += MaxPartSize {
			if _, err := w.WriteAt(make([]byte, MaxPartSize), off); err != nil {
				t.Fatalf("WriteAt(%d): %v", off, err)
			}
		}
	}

	t.Run("terminal bar sleeps only on the completing chunk", func(t *testing.T) {
		elem := newElem()
		w := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

		// Two chunks in: not the end of the file, so no sleep even though the
		// old condition would have compared the chunk length with partSize.
		start := time.Now()
		if _, err := w.WriteAt(make([]byte, MaxPartSize), 0); err != nil {
			t.Fatalf("WriteAt(0): %v", err)
		}
		if elapsed := time.Since(start); elapsed >= 100*time.Millisecond {
			t.Fatalf("first chunk slept %v, want no delay", elapsed)
		}

		// The chunk that reaches the file size must still wait for the render.
		start = time.Now()
		if _, err := w.WriteAt(make([]byte, MaxPartSize), size-MaxPartSize); err != nil {
			t.Fatalf("WriteAt(last): %v", err)
		}
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("last chunk slept %v, want the ~200ms render delay", elapsed)
		}
	})

	t.Run("gui progress never sleeps", func(t *testing.T) {
		elem := newElem()
		w := newWriteAt(elem, guiProgress{}, MaxPartSize, 0)

		start := time.Now()
		writeChunks(w, elem)

		if elapsed := time.Since(start); elapsed >= 100*time.Millisecond {
			t.Fatalf("writing a whole file took %v, want no render delay", elapsed)
		}
	})

	t.Run("withoutRenderDelay never sleeps", func(t *testing.T) {
		elem := newElem()
		w := newWriteAt(elem, nopProgress{}, MaxPartSize, 0, withoutRenderDelay())

		start := time.Now()
		writeChunks(w, elem)

		if elapsed := time.Since(start); elapsed >= 100*time.Millisecond {
			t.Fatalf("writing a whole file took %v, want no render delay", elapsed)
		}
	})

	t.Run("unknown size never sleeps", func(t *testing.T) {
		elem := newElem()
		elem.file = &fakeFile{loc: &tg.InputFileLocation{LocalID: 1}, size: 0}
		w := newWriteAt(elem, nopProgress{}, MaxPartSize, 0)

		start := time.Now()
		if _, err := w.WriteAt(make([]byte, 1024), 0); err != nil {
			t.Fatalf("WriteAt: %v", err)
		}

		if elapsed := time.Since(start); elapsed >= 100*time.Millisecond {
			t.Fatalf("unknown size slept %v, want no delay", elapsed)
		}
	})
}
