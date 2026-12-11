// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package tmedia

import (
	"strconv"

	"github.com/gotd/td/tg"
)

func GetPhotoInfo(photo *tg.MessageMediaPhoto) (*Media, bool) {
	p, ok := photo.Photo.(*tg.Photo)
	if !ok {
		return nil, false
	}

	tp, size, ok := GetPhotoSize(p.Sizes)
	if !ok {
		return nil, false
	}
	return &Media{
		InputFileLoc: &tg.InputPhotoFileLocation{
			ID:            p.ID,
			AccessHash:    p.AccessHash,
			FileReference: p.FileReference,
			ThumbSize:     tp,
		},
		// Telegram photo is compressed, and extension is always jpg.
		Name: strconv.FormatInt(p.ID, 10) + ".jpg", // unique name
		Size: int64(size),
		DC:   p.DCID,
		Date: int64(p.Date),
	}, true
}

func GetPhotoSize(sizes []tg.PhotoSizeClass) (string, int, bool) {
	// A *tg.Photo with zero Sizes is a legal server value (deleted, stripped or
	// forwarded without sizes). GetPhotoInfo reaches this from the HTTP handler
	// goroutine with no recover, so an out-of-range index would take down the
	// whole file-picker endpoint for that chat.
	if len(sizes) == 0 {
		return "", 0, false
	}

	size := sizes[len(sizes)-1]
	switch s := size.(type) {
	case *tg.PhotoSize:
		return s.Type, s.Size, true
	case *tg.PhotoSizeProgressive:
		// Same story one level down: a progressive size may carry no byte
		// lengths at all.
		if len(s.Sizes) == 0 {
			return "", 0, false
		}
		return s.Type, s.Sizes[len(s.Sizes)-1], true
	}

	return "", 0, false
}
