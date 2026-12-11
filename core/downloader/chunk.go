// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package downloader

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-faster/errors"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/errgroup"
)

const (
	// defaultChunkTimeout bounds a single upload.getFile RPC when
	// Options.ChunkTimeout is zero.
	defaultChunkTimeout = 60 * time.Second

	// maxChunkAttempts is how many times a single chunk is requested before the
	// download gives up on it.
	maxChunkAttempts = 8

	// retryBackoffBase and retryBackoffMax bound the exponential backoff
	// between two attempts of the same chunk.
	retryBackoffBase = 500 * time.Millisecond
	retryBackoffMax  = 10 * time.Second
)

// errNotRefresher is returned when Telegram expired the file reference of an
// element that cannot re-resolve it. Retrying is pointless, so it is reported
// as a permanent failure.
var errNotRefresher = errors.New("element does not implement Refresher")

// chunkFetcher is the part of *tg.Client used by the chunk engine. Keeping it an
// interface lets tests fake upload.getFile without a network or credentials.
type chunkFetcher interface {
	UploadGetFile(ctx context.Context, req *tg.UploadGetFileRequest) (tg.UploadFileClass, error)
}

// locState holds the file location shared by all chunk workers.
//
// Telegram can invalidate a file reference at any moment, and every worker
// hitting the same expired reference would otherwise re-resolve it separately.
// The generation counter makes concurrent refreshes collapse into one call: a
// worker only refreshes if the generation it observed is still current.
type locState struct {
	mu  sync.Mutex
	loc tg.InputFileLocationClass
	gen int64
}

func newLocState(loc tg.InputFileLocationClass) *locState {
	return &locState{loc: loc}
}

// get returns the current location and its generation.
func (s *locState) get() (tg.InputFileLocationClass, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.loc, s.gen
}

// refresh replaces the location if no other worker did it since seenGen was
// observed. Otherwise it is a no-op: the caller simply retries with the newer
// location.
func (s *locState) refresh(ctx context.Context, elem Elem, seenGen int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.gen != seenGen {
		return nil
	}

	r, ok := elem.(Refresher)
	if !ok {
		return errNotRefresher
	}

	loc, err := r.Refresh(ctx)
	if err != nil {
		return errors.Wrap(err, "refresh file location")
	}
	if loc == nil {
		return errors.New("refresh file location: nil location")
	}

	s.loc = loc
	s.gen++

	return nil
}

// retryableError marks a failed attempt that is worth repeating, e.g. a short
// upload.getFile response.
type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func retryable(err error) error { return &retryableError{err: err} }

func isRetryable(err error) bool {
	var r *retryableError
	return errors.As(err, &r)
}

// downloadRange downloads [start, size) of elem into w using threads concurrent
// workers. It returns nil only if every byte of the range was written.
func (d *Downloader) downloadRange(
	ctx context.Context, client chunkFetcher, elem Elem,
	start, size int64, threads int, w *writeAt,
) error {
	if start >= size {
		return nil
	}
	if threads < 1 {
		threads = 1
	}

	ls := newLocState(elem.File().Location())

	// Chunks are handed out by an atomic counter, so a slow worker never blocks
	// the others and the work stays balanced.
	n := (size - start + MaxPartSize - 1) / MaxPartSize
	var next atomic.Int64

	g, gctx := errgroup.WithContext(ctx)

	for i := 0; i < threads; i++ {
		g.Go(func() error {
			for {
				idx := next.Add(1) - 1
				if idx >= n {
					return nil
				}

				off := start + idx*MaxPartSize
				// want 是这个 chunk 真正需要的字节数；发给 Telegram 的 limit
				// 必须是 4096 的整数倍（offset 也是），否则 upload.getFile
				// 直接返回 400 LIMIT_INVALID。最后一小块向上取整后请求，
				// 拿回来再截断。
				want := int(min(int64(MaxPartSize), size-off))

				data, err := d.fetchChunk(gctx, client, ls, elem, off, want)
				if err != nil {
					return err
				}

				if _, err := w.WriteAt(data, off); err != nil {
					return errors.Wrapf(err, "write chunk offset=%d limit=%d", off, want)
				}
			}
		})
	}

	return g.Wait()
}

// fetchChunk fetches a single chunk with bounded retries.
//
// want is the exact number of bytes the caller still needs at off. The limit
// sent to Telegram is rounded up to a multiple of 4096 (upload.getFile rejects
// anything else with LIMIT_INVALID) and the answer is truncated back to want.
//
// Every attempt has its own timeout, so a stalled TCP stream fails the attempt
// instead of hanging the worker forever; the retry then picks up a fresh
// connection. FLOOD_WAIT, RPC timeouts, expired file references and transient
// network errors are all retried, anything else fails the download.
func (d *Downloader) fetchChunk(
	ctx context.Context, client chunkFetcher, ls *locState,
	elem Elem, off int64, want int,
) ([]byte, error) {
	reqLimit := (want + uploadLimitAlign - 1) / uploadLimitAlign * uploadLimitAlign
	if reqLimit > MaxPartSize {
		reqLimit = MaxPartSize
	}

	timeout := d.opts.ChunkTimeout
	if timeout <= 0 {
		timeout = defaultChunkTimeout
	}

	var lastErr error

	for attempt := 1; attempt <= maxChunkAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		loc, gen := ls.get()

		data, err := fetchOnce(ctx, client, loc, off, reqLimit, want, timeout)
		if err == nil {
			return data, nil
		}
		lastErr = err

		// The caller's context wins over a per-attempt deadline or a transport
		// error caused by it.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}

		// FLOOD_WAIT: FloodWait slept for the required duration already, so the
		// next attempt can start right away.
		if ok, ferr := tgerr.FloodWait(ctx, err); ok {
			continue
		} else if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(ferr, ctxErr) {
			// The wait itself was interrupted.
			return nil, ctxErr
		}

		// Telegram invalidated the file reference: re-resolve the location once
		// per generation and retry the same chunk against it.
		if tg.IsFileReferenceExpired(err) ||
			tg.IsFileReferenceInvalid(err) ||
			tg.IsFileReferenceEmpty(err) {
			if rerr := ls.refresh(ctx, elem, gen); rerr != nil {
				return nil, errors.Wrapf(rerr, "chunk offset=%d limit=%d", off, want)
			}

			continue
		}

		if tgerr.Is(err, tg.ErrTimeout) || retryableNetwork(err) || isRetryable(err) {
			if berr := sleepBackoff(ctx, attempt, d.retryBackoffBase); berr != nil {
				return nil, berr
			}

			continue
		}

		return nil, errors.Wrapf(err, "chunk offset=%d limit=%d", off, want)
	}

	return nil, errors.Wrapf(lastErr,
		"chunk offset=%d limit=%d after %d attempts", off, want, maxChunkAttempts)
}

// fetchOnce performs a single upload.getFile request.
func fetchOnce(
	ctx context.Context, client chunkFetcher,
	loc tg.InputFileLocationClass, off int64, reqLimit, want int, timeout time.Duration,
) ([]byte, error) {
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req := &tg.UploadGetFileRequest{
		Location: loc,
		Offset:   off,
		Limit:    reqLimit,
	}
	// Precise disables the server-side checks on offset/limit, so a chunk in the
	// middle of a file is served as asked instead of being rounded.
	req.SetPrecise(true)
	// CDN downloads are disabled by design: the redirect has to be followed
	// manually and tdl never did that.
	req.SetCDNSupported(false)

	res, err := client.UploadGetFile(actx, req)
	if err != nil {
		return nil, err
	}

	switch f := res.(type) {
	case *tg.UploadFile:
		switch {
		case len(f.Bytes) == 0:
			return nil, retryable(errors.New("empty chunk"))
		case len(f.Bytes) < want:
			// The caller needs `want` bytes; the request was rounded up to
			// reqLimit, so a short answer means the chunk was cut off.
			return nil, retryable(errors.Errorf("short chunk: got %d of %d bytes", len(f.Bytes), want))
		case len(f.Bytes) > want:
			return f.Bytes[:want], nil
		default:
			return f.Bytes, nil
		}
	case *tg.UploadFileCDNRedirect:
		return nil, errors.New("unexpected CDN redirect: CDN downloads are disabled")
	default:
		return nil, errors.Errorf("unexpected upload.getFile response type %T", res)
	}
}

// sleepBackoff waits before the next attempt of the same chunk. base is only
// overridden by tests.
func sleepBackoff(ctx context.Context, attempt int, base time.Duration) error {
	if base <= 0 {
		base = retryBackoffBase
	}

	delay := base << (attempt - 1)
	if delay > retryBackoffMax || delay <= 0 {
		delay = retryBackoffMax
	}

	t := time.NewTimer(delay)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// retryableNetwork reports whether err looks like a transient transport
// failure rather than a protocol error.
func retryableNetwork(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	if errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}

	// Windows and TUN proxies surface dropped connections as plain text without
	// a matching syscall error, e.g. "wsarecv: An existing connection was
	// forcibly closed by the remote host", so fall back to substring matching.
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"wsarecv",
		"wsasend",
		"connection reset",
		"forcibly closed",
		"broken pipe",
		"i/o timeout",
		"connection aborted",
		"unexpected eof",
		"use of closed network connection",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}

	return false
}
