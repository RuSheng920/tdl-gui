// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build windows

package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// 窗口启动状态文件：记录「上一次尝试开窗口」有没有成功。
//
// 背景：windowsgui 构建双击运行时没有控制台，窗口这条路如果被卡住或被
// WebView2 内部错误打断，用户看到的就是「点了没反应、任务管理器里也没有进程」。
// 光靠日志要用户自己去翻文件，体验太差；所以这里落一个状态文件：
//
//   - 开始尝试开窗口时写入 {started_at}（ready_at 为空）
//   - 窗口真的就绪（WebView2 控制器创建成功）后补写 {ready_at}
//
// 这个文件只用来在日志里留下「上次开窗口的结果」：shell_windows.go 每次启动
// 都会重新尝试开窗口（见那里的重试逻辑），状态文件只喂一行日志，
// 不会因为「上次没就绪」就改走浏览器模式。
//
//   - 开始尝试开窗口时写入 {started_at}（ready_at 为空）
//   - 窗口真的就绪（WebView2 控制器创建成功）后补写 {ready_at}
//   - 失败时写 {reason}

// windowStateFile 是状态文件名，放在 gui.log 同目录。
const windowStateFile = "gui-window.json"

type windowState struct {
	StartedAt int64  `json:"started_at"`         // 开始创建窗口的时间（Unix 秒）
	ReadyAt   int64  `json:"ready_at,omitempty"` // 窗口就绪的时间；0 表示没就绪
	Reason    string `json:"reason,omitempty"`   // 失败原因（写给人看）
}

// windowStatePath 返回状态文件完整路径（与 gui.log 同目录）。
func windowStatePath() string {
	return filepath.Join(filepath.Dir(guiLogPath()), windowStateFile)
}

// readWindowState 读取状态文件；不存在或解析失败时返回零值和 false。
func readWindowState() (windowState, bool) {
	var st windowState
	b, err := os.ReadFile(windowStatePath())
	if err != nil {
		return st, false
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return windowState{}, false
	}
	return st, true
}

// writeWindowState 覆盖写状态文件，失败静默（状态文件不能影响启动）。
func writeWindowState(st windowState) {
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	path := windowStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// lastWindowStartFailed 报告上一次窗口启动是否「开始了但没就绪」。
//
// 只认 24 小时以内的记录：太久以前的失败不该永久禁用窗口，
// 但也不能几分钟后就去重试一次（那样用户每次都会遇到一次「没反应」）。
func lastWindowStartFailed() (windowState, bool) {
	st, ok := readWindowState()
	if !ok || st.StartedAt == 0 || st.ReadyAt != 0 {
		return st, false
	}
	if time.Since(time.Unix(st.StartedAt, 0)) > 24*time.Hour {
		return st, false
	}
	return st, true
}
