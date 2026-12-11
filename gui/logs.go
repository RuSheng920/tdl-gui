// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap/zapcore"
)

// LogLine 是 /api/logs 与 SSE log 事件里的一行日志。
type LogLine struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// ringSize 是界面日志面板的容量。
const ringSize = 1000

// ring 是定长环形缓冲：写满后覆盖最旧的一行。
//
// 它同时被 zap core（写入）和 HTTP/SSE（读取）使用，必须自己加锁。
type ring struct {
	mu       sync.RWMutex
	lines    []LogLine
	next     int
	full     bool
	onAppend func(LogLine)
}

func newRing(size int) *ring {
	return &ring{lines: make([]LogLine, size)}
}

func (r *ring) append(line LogLine) {
	r.mu.Lock()
	r.lines[r.next] = line
	r.next = (r.next + 1) % len(r.lines)
	if r.next == 0 {
		r.full = true
	}
	fn := r.onAppend
	r.mu.Unlock()

	if fn != nil {
		fn(line)
	}
}

// snapshot 返回按时间正序排列的最近 limit 行（limit<=0 表示全部）。
func (r *ring) snapshot(limit int) []LogLine {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var all []LogLine
	if r.full {
		all = append(all, r.lines[r.next:]...)
	}
	all = append(all, r.lines[:r.next]...)

	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}

	out := make([]LogLine, len(all))
	copy(out, all)
	return out
}

// ringCore 是把 zap 日志复制进环形缓冲的 zapcore.Core。
//
// 在 gui.Run 里用 zap.WrapCore 把它套到 cmd 已经建好的 logger 上，
// 文件日志（logutil）语义完全不动，只是多一份给界面看。
type ringCore struct {
	ring   *ring
	level  zapcore.LevelEnabler
	fields []zapcore.Field
}

func newRingCore(r *ring, level zapcore.LevelEnabler) zapcore.Core {
	return &ringCore{ring: r, level: level}
}

func (c *ringCore) Enabled(l zapcore.Level) bool {
	return c.level.Enabled(l)
}

func (c *ringCore) With(fields []zapcore.Field) zapcore.Core {
	cp := make([]zapcore.Field, 0, len(c.fields)+len(fields))
	cp = append(cp, c.fields...)
	cp = append(cp, fields...)
	return &ringCore{ring: c.ring, level: c.level, fields: cp}
}

func (c *ringCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if !c.Enabled(ent.Level) {
		return ce
	}
	return ce.AddCore(ent, c)
}

func (c *ringCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	msg := ent.Message
	if extra := encodeLogFields(c.fields, fields); extra != "" {
		msg += " " + extra
	}

	c.ring.append(LogLine{
		Time:  ent.Time.Format(time.RFC3339),
		Level: ent.Level.String(),
		Msg:   msg,
	})
	return nil
}

func (c *ringCore) Sync() error { return nil }

// encodeLogFields 把结构化字段压成 "k=v k=v"，单值过长会截断，
// 避免界面日志面板被一个巨大字段撑爆。
func encodeLogFields(sets ...[]zapcore.Field) string {
	enc := zapcore.NewMapObjectEncoder()
	for _, fields := range sets {
		for _, f := range fields {
			f.AddTo(enc)
		}
	}
	if len(enc.Fields) == 0 {
		return ""
	}

	keys := make([]string, 0, len(enc.Fields))
	for k := range enc.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := fmt.Sprint(enc.Fields[k])
		if len(v) > 200 {
			v = v[:200] + "..."
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}

// handleLogs 处理 GET /api/logs?limit=300。
func (a *App) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := 300
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > ringSize {
		limit = ringSize
	}

	writeJSON(w, http.StatusOK, map[string]any{"lines": a.ring.snapshot(limit)})
}
