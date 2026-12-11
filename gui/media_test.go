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
	"fmt"
	"image"
	"net/http"
	"testing"
	"time"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestPickPhotoSize(t *testing.T) {
	sizes := []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "s", W: 100, H: 100, Size: 2 << 10},
		&tg.PhotoSize{Type: "m", W: 320, H: 320, Size: 20 << 10},
		&tg.PhotoSize{Type: "x", W: 800, H: 800, Size: 200 << 10},
		&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1, 2, 3}},
	}

	// 目标 160：只有 100 宽的不超，选它。
	if typ, _, ok := pickPhotoSize(sizes, 160, avatarMaxBytes); !ok || typ != "s" {
		t.Fatalf("target=160 应选 s，得到 %q ok=%v", typ, ok)
	}

	// 目标 640：320 宽是上限内的最大者。
	if typ, size, ok := pickPhotoSize(sizes, 640, avatarMaxBytes); !ok || typ != "m" || size != 20<<10 {
		t.Fatalf("target=640 应选 m/20KB，得到 %q/%d ok=%v", typ, size, ok)
	}

	// 体积上限只有 10KB：320 宽被排除，落到 100 宽。
	if typ, _, ok := pickPhotoSize(sizes, 640, 10<<10); !ok || typ != "s" {
		t.Fatalf("maxBytes=10KB 应选 s，得到 %q ok=%v", typ, ok)
	}

	// 只有比目标大的尺寸：取最小的那个，而不是最大的。
	big := []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "x", W: 800, H: 800, Size: 1 << 10},
		&tg.PhotoSize{Type: "y", W: 1280, H: 1280, Size: 2 << 10},
	}
	if typ, _, ok := pickPhotoSize(big, 100, avatarMaxBytes); !ok || typ != "x" {
		t.Fatalf("全部超宽时应选最小的 x，得到 %q ok=%v", typ, ok)
	}

	// 只有 stripped/cached 尺寸时，没有可用缩略图。
	if _, _, ok := pickPhotoSize([]tg.PhotoSizeClass{&tg.PhotoStrippedSize{Type: "i"}}, 160, avatarMaxBytes); ok {
		t.Fatal("stripped size 不应被当成缩略图")
	}
}

func TestScaleToWidth(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 400, 200))

	out := scaleToWidth(src, 100)
	if got := out.Bounds(); got.Dx() != 100 || got.Dy() != 50 {
		t.Fatalf("400x200 缩到宽 100 应为 100x50，得到 %v", got)
	}

	// 不放大
	if out := scaleToWidth(src, 800); out.Bounds().Dx() != 400 {
		t.Fatalf("不该放大，得到宽 %d", out.Bounds().Dx())
	}
}

func TestPreviewKind(t *testing.T) {
	cases := map[string]string{
		`Z:\tmp\a.JPG`:  "image",
		"/tmp/a.webp":   "image",
		"D:\\v\\b.Mp4":  kindVideo,
		"/tmp/c.mkv":    kindVideo,
		"/tmp/note.txt": "",
		"":              "",
	}
	for in, want := range cases {
		if got := previewKindForTest(in); got != want {
			t.Fatalf("%q 应判为 %q，得到 %q", in, want, got)
		}
	}
}

// previewKindForTest 与前端 previewKind 保持一致的判据（扩展名白名单）。
func previewKindForTest(p string) string {
	switch {
	case isImageFile(p):
		return "image"
	case isVideoFile(p):
		return kindVideo
	}
	return ""
}

// ---------------------------------- 负缓存 ----------------------------------

// TestAvatarFailureClassification 检查只有「确实没有头像」才允许写负缓存。
//
// 负缓存一写就是 5 分钟的 404：一次网络抖动 / FLOOD_WAIT 会把整个侧边栏的
// 头像钉死成「没有」。原来任何错误都 markMiss。
func TestAvatarFailureClassification(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		n         int
		wantCache bool
		wantCode  int
	}{
		{"确实没有头像", errNoPhoto, 0, true, http.StatusNotFound},
		{"传输错误", errors.New("FLOOD_WAIT_30"), 0, false, http.StatusBadGateway},
		{"超时", context.DeadlineExceeded, 0, false, http.StatusBadGateway},
		{"包装过的 errNoPhoto", fmt.Errorf("取图: %w", errNoPhoto), 0, true, http.StatusNotFound},
		{"拿到字节但认不出", nil, 0, false, http.StatusBadGateway},
	}
	for _, c := range cases {
		cache, code, msg := avatarFailure(c.err, c.n)
		if cache != c.wantCache || code != c.wantCode {
			t.Fatalf("%s: cache=%v code=%d，期望 %v/%d（msg=%q）",
				c.name, cache, code, c.wantCache, c.wantCode, msg)
		}
	}
}

// TestMsgThumbFailureClassification 检查缩略图负缓存的三条规则：
// m == nil（消息在论坛子话题里）不写、媒体真没缩略图才写、解码失败不写。
func TestMsgThumbFailureClassification(t *testing.T) {
	cases := []struct {
		name       string
		hasThumb   bool
		decodeFail bool
		wantCache  bool
		wantCode   int
	}{
		{"消息不在当前话题", false, false, false, http.StatusNotFound},
		{"媒体确实没有缩略图", true, false, true, http.StatusNotFound},
		{"字节认不出", false, true, false, http.StatusBadGateway},
	}
	for _, c := range cases {
		cache, code, msg := msgThumbFailure(c.hasThumb, c.decodeFail)
		if cache != c.wantCache || code != c.wantCode {
			t.Fatalf("%s: cache=%v code=%d，期望 %v/%d（msg=%q）",
				c.name, cache, code, c.wantCache, c.wantCode, msg)
		}
	}
}

// TestIsPeerNotFound 检查「真的找不到」和「路上出了事」能分开：
// GetInputPeer 最多发三次实时 RPC，网络抖动不能报成「找不到这个会话」。
func TestIsPeerNotFound(t *testing.T) {
	notFound := []struct {
		name string
		err  error
	}{
		{"PeerNotFoundError", &peers.PeerNotFoundError{Peer: &tg.PeerUser{UserID: 1}}},
		{"PhoneNotFoundError", &peers.PhoneNotFoundError{Phone: "+100"}},
		{"RPC USERNAME_NOT_OCCUPIED", tgerr.New(400, "USERNAME_NOT_OCCUPIED")},
		{"RPC CHANNEL_INVALID", tgerr.New(400, "CHANNEL_INVALID")},
		{"RPC USER_ID_INVALID", tgerr.New(400, "USER_ID_INVALID")},
		{"tutil 拍平的 CHANNEL_INVALID", fmt.Errorf("failed to get result from 123：%v", tgerr.New(400, "CHANNEL_INVALID"))},
		{"deeplink 域名不合法", errors.New("validate domain: must start with lower letter")},
	}
	for _, c := range notFound {
		if !isPeerNotFound(c.err) {
			t.Fatalf("%s 应判为「真的找不到」", c.name)
		}
	}

	transport := []struct {
		name string
		err  error
	}{
		{"FLOOD_WAIT", tgerr.New(420, "FLOOD_WAIT_30")},
		{"超时", context.DeadlineExceeded},
		{"取消", context.Canceled},
		{"连接断了", errors.New("connection reset by peer")},
		{"tutil 拍平的传输错误", fmt.Errorf("failed to get result from 123：%v", errors.New("i/o timeout"))},
		{"nil", nil},
	}
	for _, c := range transport {
		if isPeerNotFound(c.err) {
			t.Fatalf("%s 不该判为「真的找不到」（会缓存成 404）", c.name)
		}
	}
}

// TestMediaMissRespectsCap 检查负缓存有容量上限（4096），满了淘汰最旧的，
// 并且 reset() 能清空。
func TestMediaMissRespectsCap(t *testing.T) {
	var m mediaState

	// 写满再加一条：不能无限长。
	for i := 0; i < mediaMissMax+10; i++ {
		m.markMiss(fmt.Sprintf("avatar:%d:false", i))
	}

	m.mu.Lock()
	n := len(m.miss)
	m.mu.Unlock()
	if n > mediaMissMax {
		t.Fatalf("负缓存有 %d 条，超过上限 %d", n, mediaMissMax)
	}
	if n == 0 {
		t.Fatal("负缓存被清空了")
	}

	// 最早那几条必须被淘汰。
	if m.missed("avatar:0:false") {
		t.Fatal("最旧的条目应该被淘汰")
	}
	// 最新的一条必须还在。
	if !m.missed(fmt.Sprintf("avatar:%d:false", mediaMissMax+9)) {
		t.Fatal("最新的条目不该被淘汰")
	}

	// reset() 清空：换号/注销之后旧账号的「确实没有」对新账号不成立。
	m.reset()
	m.mu.Lock()
	n = len(m.miss)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("reset 后还剩 %d 条", n)
	}
	if m.missed("avatar:0:false") {
		t.Fatal("reset 后不该命中负缓存")
	}
}

// TestMediaMissTTLExpires 检查负缓存 5 分钟后自动失效。
func TestMediaMissTTLExpires(t *testing.T) {
	var m mediaState
	m.markMiss("k")

	if !m.missed("k") {
		t.Fatal("刚写入应该命中")
	}

	m.mu.Lock()
	m.miss["k"] = mediaMiss{at: time.Now().Add(-mediaMissTTL - time.Second), seq: 1}
	m.mu.Unlock()

	if m.missed("k") {
		t.Fatal("过期后不该命中")
	}
	m.mu.Lock()
	_, still := m.miss["k"]
	m.mu.Unlock()
	if still {
		t.Fatal("过期条目应被顺手删掉")
	}
}
