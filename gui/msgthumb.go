// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

// 消息缩略图：GET /api/msgthumb?chat=<id|@username>&id=<消息ID>&w=<16..512>
//
// 聊天界面里每条图片/视频消息都要先出一张小图。原图动辄几 MB，一屏几十条就是几百 MB，
// 所以这里只取 Telegram 侧的缩略图——图片取合适档位的 PhotoSize，视频/文件取 Document 的
// Thumbs，绝不下原文件。按 chat:id:w 缓到磁盘，来回滚动列表不会反复打 Telegram。

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/util/tutil"
)

const (
	// msgThumbDefaultWidth 是缩略图默认宽度（像素）。
	msgThumbDefaultWidth = 320
	// msgThumbMinWidth / msgThumbMaxWidth 是宽度允许范围，超出就按默认值处理。
	msgThumbMinWidth = 16
	msgThumbMaxWidth = 512
	// msgThumbMaxBytes 是单张缩略图的拉取上限：正常缩略图几十 KB，
	// 真取到 1MB 说明这档「缩略图」不正常，没必要继续读。
	msgThumbMaxBytes = 1 << 20
	// msgThumbCacheAge 是给浏览器缓存缩略图的时长（秒）。
	msgThumbCacheAge = 86400
)

// handleMsgThumb 返回某条消息的缩略图（JPEG）。
//
// 没有媒体、或该媒体没有缩略图 → 404；未登录 → 401。
func (a *App) handleMsgThumb(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) && !requireMethod(w, r, http.MethodHead) {
		return
	}

	c, kvd, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("chat"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "缺少 chat 参数")
		return
	}
	id, err := strconv.Atoi(strings.TrimSpace(q.Get("id")))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "缺少或非法的 id 参数")
		return
	}
	width := msgThumbDefaultWidth
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("w"))); err == nil && v >= msgThumbMinWidth && v <= msgThumbMaxWidth {
		width = v
	}

	// 缓存 key 就是契约里的 chat:id:w：同一消息不同宽度各存一份，换宽度不用重拉。
	key := fmt.Sprintf("%s:%d:%d", name, id, width)
	cp := a.cachePath("msgthumb", key, ".jpg")
	if b, ok := readCached(cp); ok {
		writeBlob(w, r, b, imageType(b), msgThumbCacheAge)
		return
	}
	if a.media.missed(key) {
		writeError(w, http.StatusNotFound, "这条消息没有缩略图")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), mediaReqTimeout)
	defer cancel()

	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(c.API())
	peer, err := tutil.GetInputPeer(ctx, manager, name)
	if err != nil {
		// 同 handleAvatar：网络抖动/FLOOD_WAIT 不是「会话不存在」，给 502 不写缓存。
		if isPeerNotFound(err) {
			writeError(w, http.StatusNotFound, "找不到这个会话")
			return
		}
		a.log.Warn("解析会话失败", zap.String("chat", name), zap.Error(err))
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取会话失败：%v", err))
		return
	}

	m, err := a.getMessage(ctx, c.API(), peer.InputPeer(), id)
	if err != nil {
		a.log.Warn("读取单条消息失败", zap.String("chat", name), zap.Int("id", id), zap.Error(err))
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取消息失败：%v", err))
		return
	}
	if m == nil {
		cache, code, msg := msgThumbFailure(false, false)
		a.log.Debug("消息不在当前话题里", zap.String("chat", name), zap.Int("id", id))
		if cache {
			a.media.markMiss(key)
		}
		writeError(w, code, msg)
		return
	}

	loc, dc, ok := thumbLocation(m, width)
	if !ok {
		cache, code, msg := msgThumbFailure(true, false)
		if cache {
			a.media.markMiss(key)
		}
		writeError(w, code, msg)
		return
	}
	// 缩略图可能落在别的 DC 上，走 DC 池能省掉一次 FILE_MIGRATE 往返。
	api := a.media.client(ctx, c, dc)
	b, err := fetchAll(ctx, api, loc, msgThumbMaxBytes)
	if err != nil {
		a.log.Warn("拉取消息缩略图失败", zap.String("chat", name), zap.Int("id", id), zap.Error(err))
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取缩略图失败：%v", err))
		return
	}
	ctype := imageType(b)
	if ctype == "" {
		cache, code, msg := msgThumbFailure(false, true)
		a.log.Warn("缩略图字节无法识别", zap.String("chat", name), zap.Int("id", id), zap.Int("bytes", len(b)))
		if cache {
			a.media.markMiss(key)
		}
		writeError(w, code, msg)
		return
	}

	a.media.clearMiss(key)
	writeCached(cp, b)
	writeBlob(w, r, b, ctype, msgThumbCacheAge)
}

// msgThumbFailure 分类一次缩略图失败，给出「能不能写负缓存」与「该回什么状态码」。
//
//	hasThumb=false, decodeFail=false → m == nil：消息不在 General 话题里
//	（getMessage 没传 TopMsgID，论坛子话题的消息也会落这里）。404，**不写**负缓存。
//	hasThumb=true                     → 媒体确实没有缩略图。404，**写**负缓存。
//	decodeFail=true                   → 拉到了字节但不是图片。502，**不写**负缓存。
//
// 负缓存一写就是 5 分钟的 404，只有「这个媒体真的没有缩略图」才值得缓存。
func msgThumbFailure(hasThumb, decodeFail bool) (cache bool, code int, msg string) {
	switch {
	case decodeFail:
		return false, http.StatusBadGateway, "缩略图数据无法识别"
	case hasThumb:
		return true, http.StatusNotFound, "这条消息没有缩略图"
	default:
		return false, http.StatusNotFound, "找不到这条消息"
	}
}

// getMessage 取会话里的某一条消息，没有则返回 nil。
//
// 用 getHistory + offsetID=id+1 取「比它新的都不要」的第一条：普通群和频道都通用，
// 而 messages.getMessages 对频道不适用（频道要带 channel 参数）。
func (a *App) getMessage(ctx context.Context, api *tg.Client, ip tg.InputPeerClass, id int) (*tg.Message, error) {
	res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer:     ip,
		OffsetID: id + 1,
		Limit:    1,
	})
	if err != nil {
		return nil, err
	}
	for _, m := range messageList(res) {
		if mm, ok := m.(*tg.Message); ok && mm != nil && mm.ID == id {
			return mm, nil
		}
	}
	return nil, nil
}

// thumbLocation 从消息里找出缩略图的位置和它所在的 DC。
//
// 只认缩略图：图片取合适档位的 PhotoSize，文件/视频取 Document 的 Thumbs。
// 返回 false 表示这条消息没有缩略图（纯文本、投票、被清理过的文件等）。
func thumbLocation(m *tg.Message, width int) (tg.InputFileLocationClass, int, bool) {
	media, ok := m.GetMedia()
	if !ok {
		return nil, 0, false
	}

	switch v := media.(type) {
	case *tg.MessageMediaPhoto:
		p, ok := v.Photo.(*tg.Photo)
		if !ok || p == nil {
			return nil, 0, false
		}
		typ, _, ok := pickPhotoSize(p.Sizes, width, msgThumbMaxBytes)
		if !ok {
			return nil, 0, false
		}
		return &tg.InputPhotoFileLocation{
			ID:            p.ID,
			AccessHash:    p.AccessHash,
			FileReference: p.FileReference,
			ThumbSize:     typ,
		}, p.DCID, true

	case *tg.MessageMediaDocument:
		doc, ok := v.Document.(*tg.Document)
		if !ok || doc == nil {
			return nil, 0, false
		}
		thumbs, ok := doc.GetThumbs()
		if !ok || len(thumbs) == 0 {
			return nil, 0, false
		}
		typ, _, ok := pickPhotoSize(thumbs, width, msgThumbMaxBytes)
		if !ok {
			return nil, 0, false
		}
		return &tg.InputDocumentFileLocation{
			ID:            doc.ID,
			AccessHash:    doc.AccessHash,
			FileReference: doc.FileReference,
			ThumbSize:     typ,
		}, doc.DCID, true
	}

	return nil, 0, false
}
