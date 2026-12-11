// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windowsgui

package main

// 带 windowsgui 标签构建时（Windows 图形界面版），双击 exe 没有参数，
// 默认就进 gui 子命令；不打这个标签的普通构建仍然是纯 CLI，行为与原来完全一致。
//
// 用 init 而不是直接声明变量，是为了让 main.go 里的 defaultCmd 保持唯一声明，
// 两种构建方式都能编译。
func init() {
	defaultCmd = "gui"
}
