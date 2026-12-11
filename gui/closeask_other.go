// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !windows

package gui

// 非 Windows 平台没有原生窗口，也就没有「点 × 时问要不要留在托盘」这件事
// （shell_other.go 的 runWindow 直接开浏览器）。这里保留同名函数只为让
// RequestQuit 在各平台编译一致，实际不做任何事。
func SuppressCloseAsk() {}
