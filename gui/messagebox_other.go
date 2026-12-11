// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package gui

import "os"

// ShowError 在非 Windows 平台上只写 stderr——那边本来就有控制台。
func ShowError(title, msg string) {
	_, _ = os.Stderr.WriteString("tdl gui: " + title + ": " + msg + "\n")
}
