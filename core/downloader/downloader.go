// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package downloader

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/downloader"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/logctx"
	"github.com/iyear/tdl/core/util/tutil"
)

// MaxPartSize refer to https://core.telegram.org/api/files#downloading-files
const MaxPartSize = 1024 * 1024

// uploadLimitAlign is the granularity Telegram requires for upload.getFile
// offset/limit: both must be multiples of 4096, otherwise the server answers
// 400 LIMIT_INVALID.
const uploadLimitAlign = 4096

type Downloader struct {
	opts Options

	// retryBackoffBase overrides the first retry delay of a chunk; zero means
	// retryBackoffBase. It exists so tests do not wait for real backoff, it is
	// not part of the public API.
	retryBackoffBase time.Duration
}

type Options struct {
	Pool     dcpool.Pool
	Threads  int
	Iter     Iter
	Progress Progress

	// ChunkTimeout bounds a single upload.getFile RPC. Zero means the default
	// of 60s.
	//
	// Without it a stalled connection blocks the worker goroutine until the
	// transport gives up, so one dead TCP stream can hang a whole file.
	ChunkTimeout time.Duration
}

func New(opts Options) *Downloader {
	return &Downloader{
		opts: opts,
	}
}

func (d *Downloader) Download(ctx context.Context, limit int) error {
	wg, wgctx := errgroup.WithContext(ctx)
	wg.SetLimit(limit)

	var (
		mu     sync.Mutex
		failed []error
	)

	for d.opts.Iter.Next(wgctx) {
		elem := d.opts.Iter.Value()

		wg.Go(func() error {
			d.opts.Progress.OnAdd(elem)

			err := d.download(wgctx, elem)
			if err != nil {
				// canceled by user, so we directly return error to stop all
				if errors.Is(err, context.Canceled) {
					d.opts.Progress.OnDone(elem, err)
					return errors.Wrap(err, "download")
				}

				// don't stop other files, but report the failure to the caller
				logctx.
					From(ctx).
					Error("Download error",
						zap.Any("element", elem),
						zap.Error(err),
					)

				mu.Lock()
				failed = append(failed, errors.Wrapf(err, "file %q", elemName(elem)))
				mu.Unlock()
			}

			// Always hand the real per-file error to the progress hook: it keeps
			// the partial .tmp for resume, and a failed file must not be
			// reported as done.
			d.opts.Progress.OnDone(elem, err)

			return nil
		})
	}

	if err := d.opts.Iter.Err(); err != nil {
		return errors.Wrap(err, "iter")
	}

	if err := wg.Wait(); err != nil {
		return err
	}

	// Everything was downloaded or skipped, but some files failed: the caller
	// has to know that the run was not successful.
	if len(failed) > 0 {
		return errors.Wrapf(errors.Join(failed...), "%d file(s) failed", len(failed))
	}

	return nil
}

func (d *Downloader) download(ctx context.Context, elem Elem) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	logctx.From(ctx).Debug("Start download elem",
		zap.Any("elem", elem))

	client := d.opts.Pool.Client(ctx, elem.File().DC())
	if elem.AsTakeout() {
		client = d.opts.Pool.Takeout(ctx, elem.File().DC())
	}

	size := elem.File().Size()
	if size <= 0 {
		// Unknown size: we cannot compute a chunk plan, so fall back to the
		// legacy loop which reads until Telegram returns an empty chunk.
		_, err := downloader.NewDownloader().WithPartSize(MaxPartSize).
			Download(client, elem.File().Location()).
			WithThreads(tutil.BestThreads(0, d.opts.Threads)).
			Parallel(ctx, newWriteAt(elem, d.opts.Progress, MaxPartSize, 0))
		if err != nil {
			return errors.Wrap(err, "download")
		}

		return nil
	}

	var start int64
	if r, ok := elem.(Resumer); ok {
		start = r.ResumeOffset()
	}
	start = min(max(start, 0), size)

	threads := tutil.BestThreads(size-start, d.opts.Threads)
	if threads < 1 {
		threads = 1
	}

	w := newWriteAt(elem, d.opts.Progress, MaxPartSize, start)
	if err := d.downloadRange(ctx, client, elem, start, size, threads, w); err != nil {
		return errors.Wrap(err, "download")
	}

	// The engine reports success per chunk, so verify the whole file is there
	// instead of trusting that every worker saw its part.
	if got := w.Downloaded(); got != size {
		return errors.Errorf("incomplete download: %d/%d bytes", got, size)
	}

	return nil
}

// elemName returns a human-readable name of an element for logs and errors.
func elemName(e Elem) string {
	if n, ok := e.(interface{ Name() string }); ok {
		if name := n.Name(); name != "" {
			return name
		}
	}

	if f, ok := e.To().(*os.File); ok && f != nil {
		return filepath.Base(f.Name())
	}

	return "unknown"
}
