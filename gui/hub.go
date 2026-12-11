// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"encoding/json"
	"sync"
)

// event 是一条待发送的 SSE 事件。
type event struct {
	name string
	data []byte
}

// hub 是 SSE 广播中心：每个浏览器连接一个带缓冲的 channel。
// 缓冲满时直接丢弃本条事件——进度类事件都是快照，下一次刷新会补齐，
// 绝不能因为某个卡住的连接阻塞后端。
type hub struct {
	mu      sync.Mutex
	clients map[*hubClient]struct{}
}

type hubClient struct {
	ch chan event
}

func newHub() *hub {
	return &hub{clients: make(map[*hubClient]struct{})}
}

func (h *hub) subscribe() *hubClient {
	c := &hubClient{ch: make(chan event, 128)}

	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()

	return c
}

func (h *hub) unsubscribe(c *hubClient) {
	h.mu.Lock()
	if _, ok := h.clients[c]; ok {
		delete(h.clients, c)
		close(c.ch)
	}
	h.mu.Unlock()
}

// broadcast 把 payload 序列化成 JSON 后推给所有连接。
func (h *hub) broadcast(name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}

	ev := event{name: name, data: data}

	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		select {
		case c.ch <- ev:
		default: // 该连接太慢，丢事件
		}
	}
}
