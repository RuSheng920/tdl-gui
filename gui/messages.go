// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"github.com/iyear/tdl/core/storage"
	"github.com/iyear/tdl/core/tmedia"
	"github.com/iyear/tdl/core/util/tutil"
)

// 会话消息浏览：给「进群聊挑文件下载」用的只读接口。
//
// 只做一件事——按页读会话历史，把每条消息整理成界面能直接渲染的结构：
// 消息 ID、时间、文本摘要、媒体类型、文件名、大小。
// 真正下载走 POST /api/download 的 chats 字段（见 tasks.go）。

const (
	// messagesDefaultLimit 是一页的默认消息数。
	messagesDefaultLimit = 50
	// messagesMaxLimit 是单页上限，防止界面一次拉太多把 Telegram 打出 FLOOD_WAIT。
	messagesMaxLimit = 200
	// messagesTimeout 是单次拉取的超时。
	messagesTimeout = 45 * time.Second
)

// msgItem 是界面里的一条消息。
type msgItem struct {
	ID   int    `json:"id"`
	Date int64  `json:"date"`
	Kind string `json:"kind"` // text / photo / video / audio / document
	Text string `json:"text"` // 文本摘要（最多 90 字）
	File string `json:"file"` // 文件名（有媒体时）
	Size int64  `json:"size"`
	// HasFile 为 true 时界面才给 checkbox（能下载的只有带文件的媒体消息）。
	HasFile bool `json:"hasFile"`

	// 以下是聊天界面用的补充字段，全部 omitempty：老前端不看也不受影响。
	//
	// Out 是自己发的（界面靠右、气泡换色）。
	Out bool `json:"out,omitempty"`
	// 发送者三件套只在群（普通群/超级群）里给：频道贴子的作者就是频道本身，
	// 私聊的对方头像顶栏已经有了，逐条再画一遍纯属噪音。
	SenderID     int64  `json:"senderId,omitempty"`
	SenderName   string `json:"senderName,omitempty"`
	SenderAvatar string `json:"senderAvatar,omitempty"` // 直接给 <img src> 用的相对 URL
	// GroupedID > 0 表示和相邻消息同属一个相册，界面合成九宫格。
	GroupedID int64 `json:"groupedId,omitempty"`
	// Width/Height 是媒体原始像素，界面先占位，图加载完不跳。
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Duration 是视频/音频秒数。
	Duration int `json:"duration,omitempty"`
	// Mime 是原始 MIME。
	Mime string `json:"mime,omitempty"`
	// Thumb 为 true 表示 /api/msgthumb 能给这条消息出缩略图。
	Thumb bool `json:"thumb,omitempty"`
}

// handleChatMessages 处理 GET /api/messages?chat=&limit=&offset=&files=1。
//
// offset 传上一页返回的 next（最旧一条的消息 ID），拿更早的一页。
func (a *App) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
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

	limit := messagesDefaultLimit
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && v > 0 {
		limit = v
	}
	if limit > messagesMaxLimit {
		limit = messagesMaxLimit
	}
	offset := 0
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && v > 0 {
		offset = v
	}
	onlyFiles := q.Get("files") == "1"

	ctx, cancel := context.WithTimeout(r.Context(), messagesTimeout)
	defer cancel()

	manager := peers.Options{Storage: storage.NewPeers(kvd)}.Build(c.API())
	peer, err := tutil.GetInputPeer(ctx, manager, name)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("找不到这个会话：%v", err))
		return
	}

	res, err := c.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer:     peer.InputPeer(),
		OffsetID: offset,
		Limit:    limit,
	})
	if err != nil {
		a.log.Warn("读取会话消息失败", zap.String("chat", name), zap.Error(err))
		writeError(w, http.StatusBadGateway, fmt.Sprintf("读取消息失败：%v", err))
		return
	}

	raw := messageList(res)
	items := make([]msgItem, 0, limit)
	// 群聊才逐条带发送者。users 直接用 history 响应里自带的 Users 建索引，
	// 不为每条消息再发一次请求。
	var users map[int64]*tg.User
	if isGroupPeer(peer) {
		users = userIndex(res)
	}
	for _, m := range raw {
		mm, ok := m.(*tg.Message)
		if !ok {
			continue
		}
		it, ok := convertMessage(mm, users)
		if !ok {
			continue
		}
		if onlyFiles && !it.HasFile {
			continue
		}
		items = append(items, it)
	}

	// 翻页游标按「原始条数」算：服务消息在上面被 continue 掉了，
	// 用转换后的条数判断会在服务消息扎堆的大群里提前显示「到底」。
	next, hasMore := pagingOf(raw, limit)

	writeJSON(w, http.StatusOK, map[string]any{
		"messages": items,
		"next":     next,
		"hasMore":  hasMore,
	})
}

// pagingOf 算这一页的翻页游标。
//
// next 取最旧一条原始消息（含服务消息）的 ID：只看文件时消息是稀疏的，
// 用最后一条文件消息会卡住翻页；漏算服务消息则会让下一页与这一页重叠。
// hasMore 按原始条数判断：拿到满一页说明后面大概率还有。
func pagingOf(raw []tg.MessageClass, limit int) (next int, hasMore bool) {
	return oldestMessageID(raw), len(raw) >= limit
}

// oldestMessageID 返回这一页最旧一条原始消息的 ID（消息、服务消息、已删除的空位都算）。
func oldestMessageID(raw []tg.MessageClass) int {
	for i := len(raw) - 1; i >= 0; i-- {
		switch v := raw[i].(type) {
		case *tg.Message:
			if v != nil {
				return v.ID
			}
		case *tg.MessageService:
			if v != nil {
				return v.ID
			}
		case *tg.MessageEmpty:
			if v != nil {
				return v.ID
			}
		}
	}
	return 0
}

// isGroupPeer 判断会话是不是群（普通群/超级群）：只有群里才需要逐条显示发送者。
func isGroupPeer(peer peers.Peer) bool {
	switch p := peer.(type) {
	case peers.Chat:
		return true
	case peers.Supergroup:
		return true
	case peers.Channel:
		return p.Raw().Megagroup
	}
	return false
}

// userIndex 把 history 响应里的 Users 建成 ID → User 的索引。
func userIndex(res tg.MessagesMessagesClass) map[int64]*tg.User {
	var list []tg.UserClass
	switch v := res.(type) {
	case *tg.MessagesMessages:
		list = v.Users
	case *tg.MessagesMessagesSlice:
		list = v.Users
	case *tg.MessagesChannelMessages:
		list = v.Users
	}

	m := make(map[int64]*tg.User, len(list))
	for _, u := range list {
		if uu, ok := u.(*tg.User); ok && uu != nil {
			m[uu.ID] = uu
		}
	}
	return m
}

// applySender 补发送者信息。users 为 nil 表示当前会话不需要显示发送者。
func applySender(it *msgItem, m *tg.Message, users map[int64]*tg.User) {
	if len(users) == 0 {
		return
	}
	from, ok := m.GetFromID()
	if !ok {
		return
	}
	pu, ok := from.(*tg.PeerUser)
	if !ok || pu == nil {
		return
	}
	u, ok := users[pu.UserID]
	if !ok || u == nil {
		return
	}
	it.SenderID = u.ID
	it.SenderName = userName(u)
	// accessHash 为 0 的用户（min 用户）拼出来的头像地址也取不到，干脆不给。
	if u.AccessHash != 0 {
		it.SenderAvatar = fmt.Sprintf("/api/avatar?user=%d&ah=%d", u.ID, u.AccessHash)
	}
}

// userName 拼显示名：先姓名，没有姓名退用户名。
func userName(u *tg.User) string {
	if name := strings.TrimSpace(u.FirstName + " " + u.LastName); name != "" {
		return name
	}
	if un, ok := u.GetUsername(); ok {
		return un
	}
	return ""
}

// messageList 把三种 history 返回类型统一成消息列表。
func messageList(res tg.MessagesMessagesClass) []tg.MessageClass {
	switch v := res.(type) {
	case *tg.MessagesMessages:
		return v.Messages
	case *tg.MessagesMessagesSlice:
		return v.Messages
	case *tg.MessagesChannelMessages:
		return v.Messages
	}
	return nil
}

// convertMessage 把一条 Telegram 消息转成界面用的结构。
//
// users 是 history 响应里自带的发送者索引；为 nil 表示不填发送者信息（私聊/频道）。
// 返回 false 表示这条消息没什么可显示的（服务消息、空媒体）。
func convertMessage(m *tg.Message, users map[int64]*tg.User) (msgItem, bool) {
	if m == nil {
		return msgItem{}, false
	}
	it := msgItem{
		ID:   m.ID,
		Date: int64(m.Date),
		Text: summarizeText(m.Message, 90),
		Kind: kindText,
		Out:  m.Out,
	}
	// 相册：同一 groupedId 的相邻媒体在前端合成九宫格。
	if gid, ok := m.GetGroupedID(); ok {
		it.GroupedID = gid
	}
	applySender(&it, m, users)

	media, hasMedia := m.GetMedia()
	if !hasMedia {
		if it.Text == "" {
			// 纯服务消息（入群、改标题、置顶…）不展示
			return msgItem{}, false
		}
		return it, true
	}

	switch v := media.(type) {
	case *tg.MessageMediaPhoto:
		it.Kind = kindPhoto
		// Telegram 的图片一律转成 jpg，缩略图接口总能出图。
		it.Mime = mimeJPEG
		it.Thumb = true
		// HasFile 必须和下载器用同一个判据：app/dl/iter.go 调 tmedia.GetMedia，
		// 返回 false 就只打一条 warning 跳过。这里原来先写死 HasFile=true、
		// 拿不到信息再编一个 photo_<id>.jpg 名字——界面给的是「能下载」，
		// 任务标题也把它算进条数，用户点了却一个字节也下不下来。
		if info, ok := extractMedia(v); ok {
			it.HasFile = true
			it.File = info.Name
			it.Size = info.Size
		}
		// 原始像素取最大那档，给界面占位用（即使没有可下载尺寸也可能量得出来）。
		if p, ok := v.Photo.(*tg.Photo); ok && p != nil {
			it.Width, it.Height = largestPhotoSize(p.Sizes)
		}
	case *tg.MessageMediaDocument:
		doc, ok := v.Document.(*tg.Document)
		if !ok || doc == nil {
			return msgItem{}, false
		}
		// 同一个判据（ExtractMedia → GetDocumentInfo）：只要 Document 不是
		// *tg.Document 就返回 false，而那种情况上面已经 return 了；
		// 这里仍然走一遍，保证「界面说能下」== 「下载器真的会下」。
		if info, ok := extractMedia(v); ok {
			it.HasFile = true
			it.File = info.Name
			it.Size = info.Size
		}
		it.Kind = documentKind(doc)
		it.Mime = doc.MimeType
		applyDocAttrs(&it, doc)
		// 有 thumbs 才能出缩略图；视频封面也算在这里。
		if thumbs, ok := doc.GetThumbs(); ok && len(thumbs) > 0 {
			it.Thumb = true
		}
	default:
		// 投票、地理位置、网页预览等：只显示文本，不能下载
		if it.Text == "" {
			return msgItem{}, false
		}
	}
	return it, true
}

// extractMedia 是 tmedia.ExtractMedia 的防崩包装：判据完全一样，只是不会 panic。
//
// core/tmedia.GetPhotoSize 直接取 sizes[len(sizes)-1]，Sizes 为空时直接 panic
// （core/tmedia/photo.go:35；修复还没落）。这条消息一旦真的出现在历史里，
// 整个 /api/messages 请求就会炸。判不出来时按「不可下载」处理：
// 界面少一个勾选框，远好于谎报能下载。
func extractMedia(media tg.MessageMediaClass) (info *tmedia.Media, ok bool) {
	defer func() {
		if rec := recover(); rec != nil {
			info, ok = nil, false
		}
	}()
	return tmedia.ExtractMedia(media)
}

// largestPhotoSize 取图片里像素最大的那档，只用来给前端占位。
func largestPhotoSize(sizes []tg.PhotoSizeClass) (int, int) {
	w, h := 0, 0
	for _, s := range sizes {
		switch v := s.(type) {
		case *tg.PhotoSize:
			if v.W*v.H > w*h {
				w, h = v.W, v.H
			}
		case *tg.PhotoSizeProgressive:
			if v.W*v.H > w*h {
				w, h = v.W, v.H
			}
		case *tg.PhotoCachedSize:
			if v.W*v.H > w*h {
				w, h = v.W, v.H
			}
		}
	}
	return w, h
}

// applyDocAttrs 从文件属性里取宽高和时长：视频、图片文件、音频都可能带。
func applyDocAttrs(it *msgItem, doc *tg.Document) {
	for _, attr := range doc.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeVideo:
			it.Width, it.Height = a.W, a.H
			// 时长是 float（视频可能 12.34 秒），界面按秒显示，四舍五入。
			it.Duration = int(a.Duration + 0.5)
		case *tg.DocumentAttributeImageSize:
			it.Width, it.Height = a.W, a.H
		case *tg.DocumentAttributeAudio:
			it.Duration = a.Duration
		}
	}
}

// documentKind 按属性判断文件类型，界面用来选图标。
func documentKind(doc *tg.Document) string {
	var video, audio bool
	for _, attr := range doc.Attributes {
		switch attr.(type) {
		case *tg.DocumentAttributeVideo:
			video = true
		case *tg.DocumentAttributeAudio:
			audio = true
		case *tg.DocumentAttributeAnimated:
			video = true
		}
	}
	switch {
	case strings.HasPrefix(doc.MimeType, "video/"):
		return kindVideo
	case strings.HasPrefix(doc.MimeType, "audio/"):
		return kindAudio
	case video:
		return kindVideo
	case audio:
		return kindAudio
	default:
		return kindDocument
	}
}

// summarizeText 把消息文本压成一行摘要（按字符截断，避免切坏 UTF-8）。
func summarizeText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
