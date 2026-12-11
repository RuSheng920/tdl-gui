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
	"io"

	"github.com/gotd/td/tg"
)

type Iter interface {
	Next(ctx context.Context) bool
	Value() Elem
	Err() error
}

type Elem interface {
	File() File
	To() io.WriterAt

	AsTakeout() bool
}

// Resumer is an optional interface implemented by elements that can continue
// writing to a destination which already contains some bytes from a previous
// (interrupted) run.
//
// ResumeOffset must return the number of bytes present at the beginning of the
// destination, aligned down to the part size used by the downloader. The
// downloader will start fetching from that offset instead of zero.
type Resumer interface {
	ResumeOffset() int64
}

// Refresher is an optional interface implemented by elements whose file
// location can be re-resolved after Telegram invalidates its file reference
// (FILE_REFERENCE_EXPIRED / FILE_REFERENCE_INVALID / FILE_REFERENCE_EMPTY).
//
// Refresh is called at most once per generation: the downloader serializes
// concurrent failures and reuses the location returned by the first call.
type Refresher interface {
	Refresh(ctx context.Context) (tg.InputFileLocationClass, error)
}

type File interface {
	Location() tg.InputFileLocationClass
	Size() int64
	DC() int
}
