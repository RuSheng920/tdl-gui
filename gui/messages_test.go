// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

// TestConvertMessageText 检查纯文本消息。
func TestConvertMessageText(t *testing.T) {
	m := &tg.Message{ID: 7, Date: 1700000000, Message: "hello\n\n  world  "}
	it, ok := convertMessage(m, nil)
	if !ok {
		t.Fatal("纯文本消息不该被丢掉")
	}
	if it.Kind != kindText || it.HasFile {
		t.Fatalf("kind=%q hasFile=%v", it.Kind, it.HasFile)
	}
	if it.Text != "hello world" {
		t.Fatalf("text=%q", it.Text)
	}
}

// TestConvertMessageService 检查服务消息（既没文本也没媒体）会被跳过。
func TestConvertMessageService(t *testing.T) {
	if _, ok := convertMessage(&tg.Message{ID: 8, Date: 1700000000}, nil); ok {
		t.Fatal("服务消息不该出现在列表里")
	}
}

// TestConvertMessagePhoto 检查图片消息：名字取自 tmedia，大小取自最大的尺寸。
// 注意 tg.Message 的 Media 是条件字段，getter 只有 Flags 置了 has_media(1<<9) 才返回。
func TestConvertMessagePhoto(t *testing.T) {
	photo := &tg.Photo{
		ID: 4242, AccessHash: 1, DCID: 2,
		Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 320, H: 240, Size: 20000}},
	}
	m := &tg.Message{ID: 9, Date: 1700000000, Flags: 1 << 9, Media: &tg.MessageMediaPhoto{Photo: photo}}
	it, ok := convertMessage(m, nil)
	if !ok {
		t.Fatal("图片消息被丢掉了")
	}
	if it.Kind != kindPhoto || !it.HasFile {
		t.Fatalf("kind=%q hasFile=%v", it.Kind, it.HasFile)
	}
	if it.File != "4242.jpg" {
		t.Fatalf("file=%q", it.File)
	}
	if it.Size != 20000 {
		t.Fatalf("size=%d", it.Size)
	}
	// 图片的宽高取自最大那档 PhotoSize，缩略图接口一定能出图。
	if it.Width != 320 || it.Height != 240 {
		t.Fatalf("width=%d height=%d", it.Width, it.Height)
	}
	if !it.Thumb || it.Mime != mimeJPEG {
		t.Fatalf("thumb=%v mime=%q", it.Thumb, it.Mime)
	}
}

// TestConvertMessageVideoDocument 检查视频文件：按 mime/属性判成 video，文件名取属性里的。
func TestConvertMessageVideoDocument(t *testing.T) {
	doc := &tg.Document{
		ID: 55, AccessHash: 2, DCID: 2, Size: 1234567, MimeType: "video/mp4",
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeFilename{FileName: "holiday.mp4"},
			&tg.DocumentAttributeVideo{W: 1280, H: 720, Duration: 12},
		},
	}
	m := &tg.Message{ID: 10, Date: 1700000000, Flags: 1 << 9, Media: &tg.MessageMediaDocument{Document: doc}}
	it, ok := convertMessage(m, nil)
	if !ok {
		t.Fatal("文件消息被丢掉了")
	}
	if it.Kind != kindVideo || !it.HasFile {
		t.Fatalf("kind=%q hasFile=%v", it.Kind, it.HasFile)
	}
	if it.File != "holiday.mp4" || it.Size != 1234567 {
		t.Fatalf("file=%q size=%d", it.File, it.Size)
	}
	// 宽高/时长来自 DocumentAttributeVideo，界面拿它们先占位。
	if it.Width != 1280 || it.Height != 720 || it.Duration != 12 {
		t.Fatalf("width=%d height=%d duration=%d", it.Width, it.Height, it.Duration)
	}
	if it.Mime != "video/mp4" {
		t.Fatalf("mime=%q", it.Mime)
	}
	// 这个 Document 没有 Thumbs，就不该说能出缩略图。
	if it.Thumb {
		t.Fatal("没有 Thumbs 的文件不该标成有缩略图")
	}
}

// TestConvertMessageThumbFlag 检查带 Thumbs 的文件会标成能出缩略图。
func TestConvertMessageThumbFlag(t *testing.T) {
	doc := &tg.Document{
		ID: 56, AccessHash: 3, DCID: 2, Size: 999, MimeType: "application/pdf",
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeFilename{FileName: "a.pdf"},
		},
	}
	// Thumbs 是条件字段，得走 SetThumbs 才会置标志位（真实数据里由服务端给）。
	doc.SetThumbs([]tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 320, H: 200, Size: 8000}})
	m := &tg.Message{ID: 11, Date: 1700000000, Flags: 1 << 9, Media: &tg.MessageMediaDocument{Document: doc}}
	it, ok := convertMessage(m, nil)
	if !ok {
		t.Fatal("文件消息被丢掉了")
	}
	if !it.Thumb {
		t.Fatal("带 Thumbs 的文件应该标成有缩略图")
	}
}

// TestConvertMessageSender 检查群聊里发送者信息从 Users 索引里取，头像 URL 由后端拼好。
func TestConvertMessageSender(t *testing.T) {
	users := map[int64]*tg.User{
		42: {ID: 42, AccessHash: -777, FirstName: "Rayna", LastName: "Li"},
	}
	m := &tg.Message{ID: 12, Date: 1700000000, Message: "hi", Out: true}
	m.SetFromID(&tg.PeerUser{UserID: 42})

	it, ok := convertMessage(m, users)
	if !ok {
		t.Fatal("文本消息被丢掉了")
	}
	if !it.Out {
		t.Fatal("out 应该透传")
	}
	if it.SenderID != 42 || it.SenderName != "Rayna Li" {
		t.Fatalf("senderId=%d senderName=%q", it.SenderID, it.SenderName)
	}
	if want := "/api/avatar?user=42&ah=-777"; it.SenderAvatar != want {
		t.Fatalf("senderAvatar=%q want=%q", it.SenderAvatar, want)
	}

	// 私聊/频道不传 users，就不该带发送者信息。
	it2, _ := convertMessage(m, nil)
	if it2.SenderID != 0 || it2.SenderName != "" || it2.SenderAvatar != "" {
		t.Fatalf("非群聊不该带发送者：%+v", it2)
	}
}

// TestConvertMessageAlbumGroupedID 检查相册的 groupedId 能透传到界面。
func TestConvertMessageAlbumGroupedID(t *testing.T) {
	photo := &tg.Photo{
		ID: 77, AccessHash: 1, DCID: 2,
		Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 800, H: 600, Size: 30000}},
	}
	m := &tg.Message{
		ID: 13, Date: 1700000000,
		Flags:     1<<9 | 1<<17, // has_media + grouped_id
		Media:     &tg.MessageMediaPhoto{Photo: photo},
		GroupedID: 900001,
	}
	it, ok := convertMessage(m, nil)
	if !ok {
		t.Fatal("相册里的图片被丢掉了")
	}
	if it.GroupedID != 900001 {
		t.Fatalf("groupedId=%d", it.GroupedID)
	}
}

// TestThumbLocation 检查缩略图定位：图片取合适档位的 PhotoSize，文件取 Document 的 Thumbs，
// 纯文本没有缩略图。这是 /api/msgthumb 的核心，出错会变成「每条消息都 404」。
func TestThumbLocation(t *testing.T) {
	photo := &tg.Photo{
		ID: 88, AccessHash: 9, DCID: 4,
		Sizes: []tg.PhotoSizeClass{
			&tg.PhotoSize{Type: "s", W: 100, H: 75, Size: 3000},
			&tg.PhotoSize{Type: "m", W: 320, H: 240, Size: 20000},
		},
	}
	pm := &tg.Message{ID: 1, Flags: 1 << 9, Media: &tg.MessageMediaPhoto{Photo: photo}}
	loc, dc, ok := thumbLocation(pm, 320)
	if !ok || dc != 4 {
		t.Fatalf("photo: ok=%v dc=%d", ok, dc)
	}
	pl, isPhoto := loc.(*tg.InputPhotoFileLocation)
	if !isPhoto {
		t.Fatalf("photo: loc 类型 %T", loc)
	}
	if pl.ThumbSize != "m" || pl.ID != 88 {
		t.Fatalf("photo: thumb=%q id=%d", pl.ThumbSize, pl.ID)
	}

	doc := &tg.Document{ID: 5, AccessHash: 6, DCID: 7, MimeType: "video/mp4"}
	doc.SetThumbs([]tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 320, H: 180, Size: 9000}})
	dm := &tg.Message{ID: 2, Flags: 1 << 9, Media: &tg.MessageMediaDocument{Document: doc}}
	loc, dc, ok = thumbLocation(dm, 320)
	if !ok || dc != 7 {
		t.Fatalf("document: ok=%v dc=%d", ok, dc)
	}
	dl, isDoc := loc.(*tg.InputDocumentFileLocation)
	if !isDoc {
		t.Fatalf("document: loc 类型 %T", loc)
	}
	if dl.ThumbSize != "m" || dl.ID != 5 {
		t.Fatalf("document: thumb=%q id=%d", dl.ThumbSize, dl.ID)
	}

	if _, _, ok := thumbLocation(&tg.Message{ID: 3}, 320); ok {
		t.Fatal("纯文本不该有缩略图")
	}
}

// TestPagingCountsServiceMessages 检查翻页游标按原始条数算：
// 服务消息被跳过后既不能提前「到底」，也不能让下一页和这一页重叠。
func TestPagingCountsServiceMessages(t *testing.T) {
	raw := []tg.MessageClass{
		&tg.Message{ID: 10, Date: 1700000000, Message: "hi"},
		&tg.MessageService{ID: 9, Date: 1700000000},
		&tg.MessageService{ID: 8, Date: 1700000000},
	}
	next, hasMore := pagingOf(raw, 3)
	if !hasMore {
		t.Fatal("拿到满一页（含服务消息）时 hasMore 应为 true")
	}
	if next != 8 {
		t.Fatalf("next=%d，应该取最旧一条原始消息的 ID", next)
	}

	// 不满一页才是真到底。
	if _, more := pagingOf(raw[:2], 3); more {
		t.Fatal("不满一页时 hasMore 应为 false")
	}
}

// TestConvertMessagePhotoNotDownloadable 检查「界面说能下载」== 「下载器真的会下」。
//
// app/dl/iter.go 调 tmedia.GetMedia（= ExtractMedia），返回 false 就只打一条
// warning 跳过。原来这里先写死 HasFile=true、拿不到信息再编一个 photo_<id>.jpg，
// 于是界面给 checkbox、任务标题也把它算进条数，用户点了却一个字节也下不下来。
func TestConvertMessagePhotoNotDownloadable(t *testing.T) {
	cases := map[string]tg.MessageMediaClass{
		"photoEmpty":     &tg.MessageMediaPhoto{Photo: &tg.PhotoEmpty{ID: 1}},
		"nilSizes":       &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 2, AccessHash: 1, DCID: 2, Sizes: nil}},
		"strippedOnly":   &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 3, AccessHash: 1, DCID: 2, Sizes: []tg.PhotoSizeClass{&tg.PhotoStrippedSize{Type: "i"}}}},
		"emptyMediaType": &tg.MessageMediaPhoto{Photo: nil},
	}
	for name, media := range cases {
		m := &tg.Message{ID: 100, Date: 1700000000, Flags: 1 << 9, Media: media}
		it, ok := convertMessage(m, nil)
		if !ok {
			t.Fatalf("%s: 这条消息不该被丢掉（缩略图接口可能仍然出图）", name)
		}
		if it.HasFile {
			t.Fatalf("%s: HasFile=true，但下载器会跳过它", name)
		}
		if it.File != "" {
			t.Fatalf("%s: 不该编造文件名，got %q", name, it.File)
		}
		if it.Size != 0 {
			t.Fatalf("%s: Size=%d，期望 0", name, it.Size)
		}
		// Kind/Mime/Thumb 保持原样：缩略图接口不依赖可下载尺寸。
		if it.Kind != kindPhoto || it.Mime != mimeJPEG || !it.Thumb {
			t.Fatalf("%s: kind=%q mime=%q thumb=%v", name, it.Kind, it.Mime, it.Thumb)
		}
	}
}

// TestConvertMessageDocumentPredicate 检查文件分支也走同一个判据：
// Document 不是 *tg.Document 时下载器同样会跳过，HasFile 不能是 true。
func TestConvertMessageDocumentPredicate(t *testing.T) {
	m := &tg.Message{
		ID: 101, Date: 1700000000, Flags: 1 << 9,
		Media: &tg.MessageMediaDocument{Document: &tg.DocumentEmpty{ID: 9}},
	}
	if _, ok := convertMessage(m, nil); ok {
		t.Fatal("DocumentEmpty 不是可下载文件，不该出现在列表里")
	}

	// 正常 Document：HasFile 来自 ExtractMedia，文件名取属性里的。
	doc := &tg.Document{
		ID: 10, AccessHash: 1, DCID: 2, Size: 4096, MimeType: "application/pdf",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "x.pdf"}},
	}
	m2 := &tg.Message{ID: 102, Date: 1700000000, Flags: 1 << 9, Media: &tg.MessageMediaDocument{Document: doc}}
	it, ok := convertMessage(m2, nil)
	if !ok || !it.HasFile || it.File != "x.pdf" || it.Size != 4096 {
		t.Fatalf("ok=%v hasFile=%v file=%q size=%d", ok, it.HasFile, it.File, it.Size)
	}
}

// TestPagingEdgeCases 检查翻页游标的边界：一页全是 MessageEmpty、raw 为空、
// 以及最后一个元素是 nil 指针的情况。
func TestPagingEdgeCases(t *testing.T) {
	// 全是 MessageEmpty：游标取最旧一条的 ID，hasMore 仍按原始条数算。
	raw := []tg.MessageClass{
		&tg.MessageEmpty{ID: 5},
		&tg.MessageEmpty{ID: 4},
	}
	next, hasMore := pagingOf(raw, 2)
	if next != 4 || !hasMore {
		t.Fatalf("all-empty: next=%d hasMore=%v，期望 4/true", next, hasMore)
	}

	// raw 为空：next 必须是 0（不能越界），hasMore 为 false。
	if next, hasMore := pagingOf(nil, 50); next != 0 || hasMore {
		t.Fatalf("empty raw: next=%d hasMore=%v，期望 0/false", next, hasMore)
	}
	if got := oldestMessageID(nil); got != 0 {
		t.Fatalf("oldestMessageID(nil)=%d，期望 0", got)
	}

	// 最后一个是 nil 指针：往回找能用的那个，不能 panic 也不能返回 0。
	var nilMsg *tg.Message
	mixed := []tg.MessageClass{&tg.Message{ID: 7}, nilMsg}
	if got := oldestMessageID(mixed); got != 7 {
		t.Fatalf("nil 结尾: got=%d，期望 7", got)
	}
	var nilEmpty *tg.MessageEmpty
	if got := oldestMessageID([]tg.MessageClass{nilEmpty}); got != 0 {
		t.Fatalf("全是 nil: got=%d，期望 0", got)
	}
}

// TestSummarizeTextKeepsUTF8 检查按字符截断不会切坏多字节字符。
func TestSummarizeTextKeepsUTF8(t *testing.T) {
	in := strings.Repeat("测", 20)
	got := summarizeText(in, 5)
	if got != "测测测测测…" {
		t.Fatalf("got=%q", got)
	}
}

// TestMessageListTypes 检查三种 history 返回都能取到消息。
func TestMessageListTypes(t *testing.T) {
	msgs := []tg.MessageClass{&tg.Message{ID: 1}, &tg.Message{ID: 2}}

	cases := map[string]tg.MessagesMessagesClass{
		"messages":        &tg.MessagesMessages{Messages: msgs},
		"messagesSlice":   &tg.MessagesMessagesSlice{Messages: msgs},
		"channelMessages": &tg.MessagesChannelMessages{Messages: msgs},
	}
	for name, res := range cases {
		if got := messageList(res); len(got) != 2 {
			t.Fatalf("%s: got %d msgs", name, len(got))
		}
	}
}

// TestCleanIDs 检查勾选的消息 ID 会去重、丢掉非法值。
func TestCleanIDs(t *testing.T) {
	got := cleanIDs([]int{3, 0, -1, 3, 9, 9, 4})
	want := []int{3, 9, 4}
	if len(got) != len(want) {
		t.Fatalf("got=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got=%v want=%v", got, want)
		}
	}
}

// TestCountPickedIDs 检查会话勾选计数。
func TestCountPickedIDs(t *testing.T) {
	picks := []chatPick{{Chat: "1", IDs: []int{1, 2}}, {Chat: "2", IDs: []int{3, 0}}}
	if n := countPickedIDs(picks); n != 3 {
		t.Fatalf("n=%d", n)
	}
	if n := countPickedIDs(nil); n != 0 {
		t.Fatalf("empty n=%d", n)
	}
}
