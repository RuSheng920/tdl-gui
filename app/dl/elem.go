// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package dl

import (
	"context"
	"io"
	"os"
	"sync"

	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"

	"github.com/iyear/tdl/core/downloader"
	"github.com/iyear/tdl/core/tmedia"
)

type iterElem struct {
	id         int // tracker id for progress tracking
	logicalPos int // logical position for resume/finished tracking

	from    peers.Peer
	fromMsg *tg.Message
	file    *tmedia.Media

	to *os.File

	// resume is the number of bytes already present in to, aligned down to
	// downloader.MaxPartSize. Zero means "download from scratch".
	resume int64

	// loc is the current file location. It starts as file.InputFileLoc and is
	// replaced when Telegram invalidates the file reference mid-download
	// (FILE_REFERENCE_EXPIRED), so it needs its own lock: workers read it
	// concurrently while Refresh writes it.
	locMu sync.RWMutex
	loc   tg.InputFileLocationClass

	// refresh re-resolves the message and returns a fresh file location.
	refresh func(ctx context.Context, dc int) (tg.InputFileLocationClass, error)

	opts Options
}

func (i *iterElem) File() downloader.File { return i }

func (i *iterElem) To() io.WriterAt { return i.to }

func (i *iterElem) AsTakeout() bool { return i.opts.Takeout }

func (i *iterElem) Location() tg.InputFileLocationClass {
	i.locMu.RLock()
	defer i.locMu.RUnlock()

	if i.loc != nil {
		return i.loc
	}

	return i.file.InputFileLoc
}

func (i *iterElem) Name() string { return i.file.Name }

func (i *iterElem) Size() int64 { return i.file.Size }

func (i *iterElem) DC() int { return i.file.DC }

// ResumeOffset implements downloader.Resumer: the downloader starts from this
// offset instead of zero, so an interrupted file continues where it stopped.
func (i *iterElem) ResumeOffset() int64 { return i.resume }

// Refresh implements downloader.Refresher: it re-fetches the message and
// returns a new file location after Telegram expires the old file reference.
func (i *iterElem) Refresh(ctx context.Context) (tg.InputFileLocationClass, error) {
	if i.refresh == nil {
		return nil, errors.New("refresh is not available for this element")
	}

	loc, err := i.refresh(ctx, i.file.DC)
	if err != nil {
		return nil, err
	}

	i.locMu.Lock()
	i.loc = loc
	i.locMu.Unlock()

	return loc, nil
}
