// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package downloader

import (
	"time"

	"go.uber.org/atomic"
)

type Progress interface {
	OnAdd(elem Elem)
	OnDownload(elem Elem, state ProgressState)
	OnDone(elem Elem, err error)
	// TODO: OnLog to log something that is not an error but should be sent to the user
}

type ProgressState struct {
	Downloaded int64
	Total      int64
}

// writeAt wrapper for file to use progress bar
//
// do not need mutex because gotd has use syncio.WriteAt
type writeAt struct {
	elem     Elem
	progress Progress

	// skipDelay disables the terminal-render delay in WriteAt. It is set when
	// neither the element nor the progress drives a terminal progress bar
	// (the GUI injects its own Progress), so a download worker never sleeps
	// for nothing.
	skipDelay bool

	downloaded *atomic.Int64
}

// noTerminalBar is an optional interface an Elem or a Progress may implement to
// declare that nothing renders a terminal progress bar for this download.
//
// The delay in WriteAt exists only so a terminal bar gets one final render
// before a small file finishes. With no bar to render it is pure latency on
// the download hot path, so an implementation that reports true skips it.
type noTerminalBar interface {
	NoTerminalProgressBar() bool
}

// writeAtOption customizes a writeAt at construction time.
type writeAtOption func(*writeAt)

// withoutRenderDelay skips the 200ms terminal-render delay for this writer.
func withoutRenderDelay() writeAtOption {
	return func(w *writeAt) { w.skipDelay = true }
}

// newWriteAt creates a progress-reporting WriterAt. start is the number of
// bytes already present in the destination (the resume offset), so progress is
// reported from start instead of zero.
//
// partSize is kept for call-site compatibility; the render delay no longer
// depends on it (it used to compare the chunk length against partSize, which
// is not "the last part").
func newWriteAt(elem Elem, progress Progress, partSize int, start int64, opts ...writeAtOption) *writeAt {
	_ = partSize

	w := &writeAt{
		elem:       elem,
		progress:   progress,
		downloaded: atomic.NewInt64(start),
	}

	if p, ok := elem.(noTerminalBar); ok && p.NoTerminalProgressBar() {
		w.skipDelay = true
	}
	if p, ok := progress.(noTerminalBar); ok && p.NoTerminalProgressBar() {
		w.skipDelay = true
	}

	for _, opt := range opts {
		opt(w)
	}

	return w
}

// Downloaded returns how many bytes of the file are present, including the ones
// that were already there at the resume offset.
func (w *writeAt) Downloaded() int64 {
	return w.downloaded.Load()
}

func (w *writeAt) WriteAt(p []byte, off int64) (int, error) {
	at, err := w.elem.To().WriteAt(p, off)
	if err != nil {
		return 0, err
	}

	// Some small files may finish too fast, terminal history may not be
	// overwritten: sleep once, on the chunk that completes the file, so the
	// progress bar gets a final render.
	//
	// The old condition compared the chunk length with partSize ("at <
	// partSize"), which is not "the last part": on a resume it fires zero or
	// several times per file, and it blocks a download worker for 200ms per
	// file. The last chunk is the one that reaches the file size.
	//
	// An unknown size (0, legacy downloader path) has no last chunk to detect,
	// so it never sleeps: the delay would fire on every write instead.
	if !w.skipDelay {
		if size := w.elem.File().Size(); size > 0 && off+int64(at) >= size {
			time.Sleep(time.Millisecond * 200) // to ensure the progress render next time
		}
	}

	w.progress.OnDownload(w.elem, ProgressState{
		Downloaded: w.downloaded.Add(int64(at)),
		Total:      w.elem.File().Size(),
	})
	return at, nil
}
