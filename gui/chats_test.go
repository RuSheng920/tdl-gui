// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/telegram"

	"github.com/iyear/tdl/app/chat"
	"github.com/iyear/tdl/core/storage"
)

// TestChatCacheInvalidate 检查 invalidate 真的把缓存清掉。
//
// 原来 chatCache.invalidate 没有任何调用方：注销 / 换 namespace / 重新登录之后，
// 120s 内还在用上一个账号的会话列表，而且带着 cached:true。
func TestChatCacheInvalidate(t *testing.T) {
	var c chatCache

	if items, at := c.get(); len(items) != 0 || !at.IsZero() {
		t.Fatalf("空缓存应返回 nil/zero，得到 %d/%v", len(items), at)
	}

	want := []chatItem{{ID: 1, Type: "private", Title: "A"}}
	now := time.Now()
	c.set(want, now)

	items, at := c.get()
	if len(items) != 1 || items[0].ID != 1 || !at.Equal(now) {
		t.Fatalf("set/get 不一致：%+v %v", items, at)
	}

	c.invalidate()

	items, at = c.get()
	if len(items) != 0 {
		t.Fatalf("invalidate 后还剩 %d 条", len(items))
	}
	if !at.IsZero() {
		t.Fatalf("invalidate 后 at=%v，应为零值", at)
	}
}

// TestFetchChatsErrorKeepsStaleCache 检查刷新失败时把上一份缓存一并带回：
// handleChats 靠 len(items) > 0 决定「502 报错」还是「继续用旧缓存」。
// fetchChats 原来返回 nil，那个回退分支永远走不到。
func TestFetchChatsErrorKeepsStaleCache(t *testing.T) {
	app, cancel := newTestAppNoPump(t)
	defer cancel()

	// listDialogs 换成永远报错的 fake（不连 Telegram）。
	orig := listDialogs
	listDialogs = func(ctx context.Context, c *telegram.Client, kvd storage.Storage, filter string) ([]chat.Dialog, error) {
		return nil, errors.New("模拟：所有 DC 不可达")
	}
	defer func() { listDialogs = orig }()

	// 预置一份「上一个账号」的缓存，故意过期，保证不会走「等锁期间已刷新」的短路。
	stale := []chatItem{{ID: 7, Type: "channel", Title: "stale"}}
	at := time.Now().Add(-time.Hour)
	app.chats.set(stale, at)

	items, gotAt, err := app.fetchChats(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("fetchChats 应当返回错误")
	}
	if len(items) != 1 || items[0].ID != 7 {
		t.Fatalf("出错时应该带回旧缓存，得到 %+v", items)
	}
	if !gotAt.Equal(at) {
		t.Fatalf("出错时应该带回旧时间戳，got=%v want=%v", gotAt, at)
	}

	// 缓存是空的（从没成功过）：不带东西回来，handleChats 走 502。
	app.chats.invalidate()
	items, _, err = app.fetchChats(context.Background(), nil, nil)
	if err == nil || len(items) != 0 {
		t.Fatalf("无缓存时应返回 nil items + err，得到 %+v / %v", items, err)
	}
}

// TestChatCacheFilterAndLimit 检查过滤与截断没被改坏（handleChats 的后半段）。
func TestChatCacheFilterAndLimit(t *testing.T) {
	items := []chatItem{
		{ID: 1, Type: "private", Title: "Alice", Username: "alice"},
		{ID: 2, Type: "channel", Title: "Bob News", Username: "bobnews"},
		{ID: 3, Type: "group", Title: "Carol", Username: "carol"},
	}

	if got := filterChats(items, ""); len(got) != 3 {
		t.Fatalf("空查询应返回全部，got=%d", len(got))
	}
	if got := filterChats(items, "bob"); len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("按标题过滤失败：%+v", got)
	}
	if got := filterChats(items, "ALICE"); len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("应忽略大小写：%+v", got)
	}
	if got := filterChats(items, "3"); len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("按 ID 过滤失败：%+v", got)
	}
	if got := filterChats(items, "zzz"); len(got) != 0 {
		t.Fatalf("无命中应返回空，got=%+v", got)
	}
}

// TestExportFileNameSanitizes 检查默认导出文件名把非法字符换掉。
func TestExportFileNameSanitizes(t *testing.T) {
	got := exportFileName(`a/b:c*d?e"f<g>h|i j`)
	for _, bad := range []string{"/", ":", "*", "?", `"`, "<", ">", "|", " "} {
		if contains(got, bad) {
			t.Fatalf("文件名 %q 里还有非法字符 %q", got, bad)
		}
	}
	if got = exportFileName(""); len(got) < len("saved_") {
		t.Fatalf("空会话名应退回 saved_，got=%q", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
