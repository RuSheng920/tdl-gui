// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

// 消息媒体类型（msgItem.Kind 的取值）。
//
// 这是前端渲染分支的依据，也是 /api/messages 契约的一部分：
// 前端按 kind 决定画图/画播放器/画文件行，改字面量等于改协议。
const (
	kindText     = "text"
	kindPhoto    = "photo"
	kindVideo    = "video"
	kindAudio    = "audio"
	kindDocument = "document"
)
