// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package tmedia

import (
	"testing"

	"github.com/gotd/td/tg"
)

// A *tg.Photo with zero Sizes is a legal server value (deleted / stripped /
// forwarded without sizes). GetPhotoInfo reaches GetPhotoSize from an HTTP
// handler goroutine with no recover, so an out-of-range index used to take
// down the whole file-picker endpoint for that chat.
func TestGetPhotoSizeEmptyInputs(t *testing.T) {
	tests := []struct {
		name  string
		sizes []tg.PhotoSizeClass
	}{
		{name: "nil slice", sizes: nil},
		{name: "empty slice", sizes: []tg.PhotoSizeClass{}},
		{
			name: "progressive without byte lengths",
			sizes: []tg.PhotoSizeClass{
				&tg.PhotoSizeProgressive{Type: "y", Sizes: nil},
			},
		},
		{
			name: "progressive with empty byte lengths",
			sizes: []tg.PhotoSizeClass{
				&tg.PhotoSizeProgressive{Type: "y", Sizes: []int{}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			typ, size, ok := GetPhotoSize(tt.sizes)
			if ok {
				t.Fatalf("GetPhotoSize(%v) = (%q, %d, true), want ok=false", tt.sizes, typ, size)
			}
			if typ != "" || size != 0 {
				t.Fatalf("GetPhotoSize(%v) = (%q, %d, false), want (\"\", 0, false)", tt.sizes, typ, size)
			}
		})
	}
}

func TestGetPhotoSizeStillReturnsLastSize(t *testing.T) {
	tests := []struct {
		name     string
		sizes    []tg.PhotoSizeClass
		wantType string
		wantSize int
	}{
		{
			name: "photo size",
			sizes: []tg.PhotoSizeClass{
				&tg.PhotoSize{Type: "s", Size: 100},
				&tg.PhotoSize{Type: "x", Size: 800},
			},
			wantType: "x",
			wantSize: 800,
		},
		{
			name: "progressive picks the largest declared length",
			sizes: []tg.PhotoSizeClass{
				&tg.PhotoSizeProgressive{Type: "y", Sizes: []int{10, 20, 30}},
			},
			wantType: "y",
			wantSize: 30,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			typ, size, ok := GetPhotoSize(tt.sizes)
			if !ok {
				t.Fatalf("GetPhotoSize(%v) returned ok=false", tt.sizes)
			}
			if typ != tt.wantType || size != tt.wantSize {
				t.Fatalf("GetPhotoSize(%v) = (%q, %d), want (%q, %d)",
					tt.sizes, typ, size, tt.wantType, tt.wantSize)
			}
		})
	}
}

// An unknown size class must not panic either.
func TestGetPhotoSizeUnknownClass(t *testing.T) {
	typ, size, ok := GetPhotoSize([]tg.PhotoSizeClass{&tg.PhotoSizeEmpty{Type: "e"}})
	if ok || typ != "" || size != 0 {
		t.Fatalf("GetPhotoSize(PhotoSizeEmpty) = (%q, %d, %v), want (\"\", 0, false)", typ, size, ok)
	}
}

// GetPhotoInfo must report "no media" instead of panicking when the photo
// carries no sizes.
func TestGetPhotoInfoWithoutSizes(t *testing.T) {
	media := &tg.MessageMediaPhoto{
		Photo: &tg.Photo{
			ID:            1,
			AccessHash:    2,
			FileReference: []byte{1},
			Sizes:         nil,
		},
	}

	if m, ok := GetPhotoInfo(media); ok || m != nil {
		t.Fatalf("GetPhotoInfo(no sizes) = (%v, %v), want (nil, false)", m, ok)
	}
}
