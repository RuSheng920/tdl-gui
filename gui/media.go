// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

// 界面上的「图」：会话头像、本地图片缩略图、本地视频预览。
//
//	GET /api/avatar?chat=<id|username>&big=1   会话头像（JPEG，磁盘缓存）
//	GET /api/avatar?user=<id>&ah=<accessHash>  群成员头像（同上，直接构造 InputPeerUser）
//	GET /api/thumb?path=<绝对路径>&w=64         本地图片缩略图（JPEG，磁盘缓存）
//	GET /api/raw?path=<绝对路径>                本地视频/图片原始字节（支持 Range，可直接给 <video>）
//
// 三者都不在 gui/API.md 的冻结契约里，是给界面用的补充接口：
// 聊天列表原来只画类型图标，用户看不出是哪个群/频道；上传/下载列表里的图片视频
// 也只有一行文件名。这里把「能看到的图」补齐，前端只放 <img>/<video> 就行。

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/iyear/tdl/core/dcpool"
	"github.com/iyear/tdl/core/tclient"
	"github.com/iyear/tdl/core/util/tutil"
)

const (
	// avatarMaxBytes 头像上限：Telegram 的小头像一般 < 40KB，给足余量即可。
	avatarMaxBytes = 512 << 10
	// avatarCacheAge 是给浏览器缓存头像的时长（秒）。
	avatarCacheAge = 3600
	// mediaReqTimeout 是单次取图的超时。
	mediaReqTimeout = 30 * time.Second
	// mediaMissTTL 是「没有头像」的负缓存时长，避免列表重渲染时反复问 Telegram。
	mediaMissTTL = 5 * time.Minute
	// mediaMissMax 是负缓存条数上限：missKey 每种组合一条，不封顶会无限长。
	mediaMissMax = 4096

	// localThumbMaxBytes 是生成缩略图时允许读入的原图大小上限。
	localThumbMaxBytes = 48 << 20
	// localThumbCacheAge 是本地缩略图的浏览器缓存时长（秒）。
	localThumbCacheAge = 86400
	// localThumbDefaultWidth 是缩略图默认宽度（像素）。
	localThumbDefaultWidth = 64
)

// errNoPhoto 表示会话本身没有头像（不是网络/权限错误）。
var errNoPhoto = errors.New("这个会话没有头像")

// mediaState 缓存按 telegram.Client 复用的 DC 池：头像可能落在别的 DC 上，
// 直接连对 DC 能省掉一次 FILE_MIGRATE 往返。换号/重连后 client 指针会变，
// 看到新指针就把旧池关掉重建。
type mediaState struct {
	mu   sync.Mutex
	pool dcpool.Pool
	forC *telegram.Client

	// miss 是负缓存：key → 写入时刻与写入序号。
	miss map[string]mediaMiss
	// missSeq 给每次写入一个严格递增的序号。淘汰「最旧」靠它而不是靠时间戳：
	// 同一批写入的时间戳可能完全相同，靠时间戳扫出来的「最旧」是不确定的。
	missSeq int64
}

// mediaMiss 是一条负缓存：at 用于 TTL，seq 用于按写入顺序淘汰。
type mediaMiss struct {
	at  time.Time
	seq int64
}

// client 返回指定 DC 的客户端；dc 不可用或池建不起来时退回当前 DC。
func (m *mediaState) client(ctx context.Context, c *telegram.Client, dc int) *tg.Client {
	if dc <= 0 {
		return c.API()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.pool == nil || m.forC != c {
		if m.pool != nil {
			_ = m.pool.Close()
		}
		m.pool = dcpool.NewPool(c, 2, tclient.NewDefaultMiddlewares(context.WithoutCancel(ctx), 30*time.Second)...)
		m.forC = c
	}
	return m.pool.Client(ctx, dc)
}

// missed 判断 key 最近失败过（负缓存）。
func (m *mediaState) missed(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.miss[key]
	if !ok {
		return false
	}
	if time.Since(t.at) > mediaMissTTL {
		delete(m.miss, key)
		return false
	}
	return true
}

// markMiss 记一次「确实没有」。
//
// 只有「确实没有」才能写：写进去之后 5 分钟内同一个 key 都会直接 404，
// 一次网络抖动 / FLOOD_WAIT 就把整个侧边栏的头像钉死成「没有」。
// 容量到 mediaMissMax 时淘汰最旧的一条（按写入序号，不是按时间戳——
// 同一批写入的时间戳可能完全相同，扫时间戳选出来的「最旧」不确定）。
func (m *mediaState) markMiss(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.miss == nil {
		m.miss = make(map[string]mediaMiss)
	}
	if _, ok := m.miss[key]; !ok && len(m.miss) >= mediaMissMax {
		var oldestKey string
		var oldest mediaMiss
		found := false
		for k, v := range m.miss {
			if !found || v.seq < oldest.seq {
				oldestKey, oldest, found = k, v, true
			}
		}
		if found {
			delete(m.miss, oldestKey)
		}
	}
	m.missSeq++
	m.miss[key] = mediaMiss{at: time.Now(), seq: m.missSeq}
}

// reset 清空负缓存与 DC 池：换号 / 退出登录 / 换 namespace 之后，
// 旧账号的「确实没有」对新账号不成立。
func (m *mediaState) reset() {
	m.mu.Lock()
	m.miss = nil
	m.missSeq = 0
	pool := m.pool
	m.pool = nil
	m.forC = nil
	m.mu.Unlock()

	if pool != nil {
		_ = pool.Close()
	}
}

// clearMiss 在成功取到图后清掉负缓存。
func (m *mediaState) clearMiss(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.miss, key)
}

// handleAvatar 返回会话头像。
func (a *App) handleAvatar(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) && !requireMethod(w, r, http.MethodHead) {
		return
	}

	c, _, err := a.sess.Client()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	manager, err := a.sess.Peers()
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("chat"))
	userArg := strings.TrimSpace(q.Get("user"))
	big := q.Get("big") == "1" || q.Get("size") == "big"
	if name == "" && userArg == "" {
		writeError(w, http.StatusBadRequest, "缺少 chat 或 user 参数")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), mediaReqTimeout)
	defer cancel()

	// user=<id>&ah=<accessHash>：群聊里每条消息的发送者头像。这些人往往不在会话列表里，
	// 没法用 tutil.GetInputPeer 解析，直接构造 InputPeerUser 走同一条取图路径。
	var (
		ip      tg.InputPeerClass
		missKey string
	)
	if userArg != "" {
		uid, err := strconv.ParseInt(userArg, 10, 64)
		if err != nil || uid == 0 {
			writeError(w, http.StatusBadRequest, "user 参数不合法")
			return
		}
		ah, err := strconv.ParseInt(strings.TrimSpace(q.Get("ah")), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "缺少或非法的 ah 参数")
			return
		}
		ip = &tg.InputPeerUser{UserID: uid, AccessHash: ah}
		// 加 u 前缀，避免和「id 恰好相同的会话」共用一份缓存。
		missKey = fmt.Sprintf("avatar:u%d:%v", uid, big)
	} else {
		peer, err := tutil.GetInputPeer(ctx, manager, name)
		if err != nil {
			// GetInputPeer 最多发三次实时 RPC（channel/user/chat 各一次）。
			// 网络抖动 / FLOOD_WAIT 会在这里冒出来，原来一律当 404，
			// 结果是一次抖动让侧边栏所有会话的头像同时变成「找不到这个会话」。
			if isPeerNotFound(err) {
				writeError(w, http.StatusNotFound, "找不到这个会话")
				return
			}
			a.log.Warn("解析会话失败", zap.String("chat", name), zap.Error(err))
			writeError(w, http.StatusBadGateway, fmt.Sprintf("读取会话失败：%v", err))
			return
		}
		ip = peer.InputPeer()
		missKey = fmt.Sprintf("avatar:%d:%v", peer.ID(), big)
	}
	cp := a.cachePath("avatar", missKey, ".jpg")
	if b, ok := readCached(cp); ok {
		writeBlob(w, r, b, imageType(b), avatarCacheAge)
		return
	}
	if a.media.missed(missKey) {
		writeError(w, http.StatusNotFound, "这个会话没有头像")
		return
	}

	b, err := a.fetchAvatar(ctx, c, ip, big)
	if err != nil || len(b) == 0 {
		cache, code, msg := avatarFailure(err, len(b))
		if code == http.StatusBadGateway {
			a.log.Warn("拉取头像失败", zap.Int64("peer", tutil.GetInputPeerID(ip)), zap.Bool("big", big), zap.Error(err))
		}
		if cache {
			a.media.markMiss(missKey)
		}
		writeError(w, code, msg)
		return
	}

	a.media.clearMiss(missKey)
	writeCached(cp, b)
	writeBlob(w, r, b, imageType(b), avatarCacheAge)
}

// avatarFailure 分类一次取头像失败，给出「能不能写负缓存」与「该回什么状态码」。
//
// 只有 errNoPhoto（会话确实没有头像）才允许写负缓存：写进去之后 5 分钟内
// 同一个 key 都会直接 404，一次网络抖动 / FLOOD_WAIT 就把整个侧边栏钉死。
// 传输错误和「拿到字节但不是图片」都回 502 且不写缓存。
func avatarFailure(err error, n int) (cache bool, code int, msg string) {
	switch {
	case errors.Is(err, errNoPhoto):
		return true, http.StatusNotFound, "这个会话没有头像"
	case err != nil:
		return false, http.StatusBadGateway, fmt.Sprintf("拉取头像失败：%v", err)
	default:
		// n == 0，或者拿到了字节但 imageType 认不出来。
		return false, http.StatusBadGateway, "头像数据无法识别"
	}
}

// isPeerNotFound 判断 tutil.GetInputPeer 的错误是「真的找不到」还是「路上出了事」。
//
// tutil.GetInputPeer（core/util/tutil/tutil.go:94-118）三路尝试：
// 数字 ID 走 ResolveChannelID / ResolveUserID / ResolveChatID，失败后用
// fmt.Errorf("failed to get result from %d：%v", id, err) 把**最后一次**
// 错误包起来（%v 不是 %w，所以 errors.As 查不到里面的 RPC 错误）；
// 用户名走 manager.Resolve，会原样返回 peers 包里的 *PeerNotFoundError
// / *PhoneNotFoundError，以及 contacts.resolveUsername 的 RPC 错误。
//
// 只有下面这些算「真找不到」：
//   - *peers.PeerNotFoundError / *peers.PhoneNotFoundError（库明确表示没这个 peer）
//   - tgerr 的 USERNAME_NOT_OCCUPIED / USERNAME_INVALID / CHANNEL_INVALID /
//     USER_ID_INVALID / CHAT_ID_INVALID / PEER_ID_INVALID（服务端明确说不存在）
//   - deeplink 域名格式不合法（peers.ResolveDomain 会把它包成 "validate domain"）
//
// 其它一律按传输错误处理：网络抖动、FLOOD_WAIT、超时、context 取消都
// 会落到这里，调用方给 502 并且不写负缓存。
func isPeerNotFound(err error) bool {
	if err == nil {
		return false
	}

	var pnf *peers.PeerNotFoundError
	if errors.As(err, &pnf) {
		return true
	}
	var phnf *peers.PhoneNotFoundError
	if errors.As(err, &phnf) {
		return true
	}

	if tgerr.Is(err,
		tg.ErrUsernameNotOccupied,
		tg.ErrUsernameInvalid,
		tg.ErrChannelInvalid,
		tg.ErrUserIDInvalid,
		tg.ErrChatIDInvalid,
		tg.ErrPeerIDInvalid,
	) {
		return true
	}

	// 数字 ID 那一路被 tutil 用 %v 拍平了，errors.As 查不到 RPC 错误；
	// 只能看字面量。统一转小写再匹配，避免大小写差异漏判。
	msg := strings.ToLower(err.Error())
	for _, code := range []string{
		strings.ToLower(tg.ErrUsernameNotOccupied),
		strings.ToLower(tg.ErrUsernameInvalid),
		strings.ToLower(tg.ErrChannelInvalid),
		strings.ToLower(tg.ErrUserIDInvalid),
		strings.ToLower(tg.ErrChatIDInvalid),
		strings.ToLower(tg.ErrPeerIDInvalid),
	} {
		if strings.Contains(msg, code) {
			return true
		}
	}
	// peers.ResolveDomain 里 deeplink.ValidateDomain 的失败会被包成
	// "validate domain: …"（telegram/deeplink/domain.go 的那些 "is empty" /
	// "must start with lower letter" 短语太泛，不能直接拿来做字面量匹配）。
	return strings.Contains(msg, "validate domain")
}

// fetchAvatar 用 full info 里的 Photo 取头像：先取合适的缩略图，没有可用尺寸时取原图。
func (a *App) fetchAvatar(ctx context.Context, c *telegram.Client, ip tg.InputPeerClass, big bool) ([]byte, error) {
	photo, err := a.peerPhoto(ctx, c.API(), ip)
	if err != nil {
		return nil, err
	}

	api := a.media.client(ctx, c, photo.DCID)

	target := 160
	if big {
		target = 640
	}
	if typ, size, ok := pickPhotoSize(photo.Sizes, target, avatarMaxBytes); ok {
		loc := &tg.InputPhotoFileLocation{
			ID:            photo.ID,
			AccessHash:    photo.AccessHash,
			FileReference: photo.FileReference,
			ThumbSize:     typ,
		}
		b, err := fetchAll(ctx, api, loc, int64(size))
		if err != nil {
			return nil, err
		}
		if len(b) > 0 && imageType(b) != "" {
			return b, nil
		}
	}

	// ThumbSize 留空 = 取完整文件（小头像通常就是一张图）。
	loc := &tg.InputPhotoFileLocation{
		ID:            photo.ID,
		AccessHash:    photo.AccessHash,
		FileReference: photo.FileReference,
	}
	return fetchAll(ctx, api, loc, avatarMaxBytes)
}

// peerPhoto 从 full info 里拿会话头像；用户/频道/普通群分别走三个接口。
func (a *App) peerPhoto(ctx context.Context, api *tg.Client, ip tg.InputPeerClass) (*tg.Photo, error) {
	switch p := ip.(type) {
	case *tg.InputPeerUser:
		full, err := api.UsersGetFullUser(ctx, &tg.InputUser{UserID: p.UserID, AccessHash: p.AccessHash})
		if err != nil {
			return nil, err
		}
		if ph, ok := full.FullUser.ProfilePhoto.(*tg.Photo); ok && ph != nil {
			return ph, nil
		}
	case *tg.InputPeerChannel:
		full, err := api.ChannelsGetFullChannel(ctx, &tg.InputChannel{ChannelID: p.ChannelID, AccessHash: p.AccessHash})
		if err != nil {
			return nil, err
		}
		if cf, ok := full.FullChat.(*tg.ChannelFull); ok {
			if ph, ok := cf.ChatPhoto.(*tg.Photo); ok && ph != nil {
				return ph, nil
			}
		}
	case *tg.InputPeerChat:
		full, err := api.MessagesGetFullChat(ctx, p.ChatID)
		if err != nil {
			return nil, err
		}
		if cf, ok := full.FullChat.(*tg.ChatFull); ok {
			if ph, ok := cf.ChatPhoto.(*tg.Photo); ok && ph != nil {
				return ph, nil
			}
		}
	}
	return nil, errNoPhoto
}

// handleLocalThumb 返回本地图片的缩略图（JPEG）。
func (a *App) handleLocalThumb(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) && !requireMethod(w, r, http.MethodHead) {
		return
	}

	p := strings.TrimSpace(r.URL.Query().Get("path"))
	fi, err := statPreviewFile(p)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !isImageFile(p) {
		writeError(w, http.StatusUnsupportedMediaType, "这个文件不是图片")
		return
	}

	width := localThumbDefaultWidth
	if v := strings.TrimSpace(r.URL.Query().Get("w")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 16 && n <= 256 {
			width = n
		}
	}

	key := fmt.Sprintf("%s|%d|%d|%d", p, fi.Size(), fi.ModTime().UnixNano(), width)
	cp := a.cachePath("localthumb", key, ".jpg")
	if b, ok := readCached(cp); ok {
		writeBlob(w, r, b, mimeJPEG, localThumbCacheAge)
		return
	}

	img, err := decodeImage(p)
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, "这张图片无法解析："+err.Error())
		return
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaleToWidth(img, width), &jpeg.Options{Quality: 82}); err != nil {
		writeError(w, http.StatusInternalServerError, "生成缩略图失败")
		return
	}

	writeCached(cp, buf.Bytes())
	writeBlob(w, r, buf.Bytes(), mimeJPEG, localThumbCacheAge)
}

// handleLocalRaw 把本地文件原样发出去（支持 Range），给 <video preload="metadata"> 用。
func (a *App) handleLocalRaw(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) && !requireMethod(w, r, http.MethodHead) {
		return
	}

	p := strings.TrimSpace(r.URL.Query().Get("path"))
	fi, err := statPreviewFile(p)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !isPreviewMedia(p) {
		writeError(w, http.StatusUnsupportedMediaType, "只支持预览图片和视频")
		return
	}

	f, err := os.Open(p)
	if err != nil {
		writeError(w, http.StatusNotFound, "打开文件失败")
		return
	}
	defer f.Close()

	ctype := mediaContentType(p)
	if ctype == "" {
		ctype = mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
	}
	if ctype == "" {
		ctype = mimeOctetStream
	}
	w.Header().Set("Content-Type", ctype)
	// ServeContent 自己处理 Range / If-Modified-Since，视频拖动进度条要用它。
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// ---------------------------------- 工具 ----------------------------------

func (a *App) cachePath(prefix, key, ext string) string {
	dir := filepath.Join(a.dataDir, "cache")
	_ = os.MkdirAll(dir, 0o755)
	sum := sha1.Sum([]byte(key))
	return filepath.Join(dir, prefix+"-"+hex.EncodeToString(sum[:10])+ext)
}

func readCached(p string) ([]byte, bool) {
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return b, true
}

func writeCached(p string, b []byte) {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

func writeBlob(w http.ResponseWriter, r *http.Request, b []byte, ctype string, maxAge int) {
	if ctype == "" {
		ctype = mimeOctetStream
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", maxAge))
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

func imageType(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return mimeJPEG
	case len(b) >= 8 && b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G':
		return mimePNG
	case len(b) >= 12 && b[0] == 'R' && b[1] == 'I' && b[2] == 'F' && b[3] == 'F' &&
		b[8] == 'W' && b[9] == 'E' && b[10] == 'B' && b[11] == 'P':
		return "image/webp"
	case len(b) >= 3 && b[0] == 'G' && b[1] == 'I' && b[2] == 'F':
		return "image/gif"
	}
	return ""
}

// fetchAll 顺序拉取整个文件（offset 必须 4KB 对齐，短读即视为结束）。
//
// limit 必须「向上」取整到 4KB：小缩略图常常只有几百字节，向下取整会得到 0
// 被服务端拒绝；也不能拿声明大小当上限往回调，否则最后一段被截掉、JPEG 只有半截。
func fetchAll(ctx context.Context, api *tg.Client, loc tg.InputFileLocationClass, max int64) ([]byte, error) {
	if max <= 0 {
		max = 1 << 20
	}

	const (
		minChunk = 4096
		maxChunk = 512 << 10
	)

	out := make([]byte, 0, 64<<10)
	off := int64(0)
	for int64(len(out)) < max {
		limit := int64(maxChunk)
		if rem := max - int64(len(out)); rem < limit {
			limit = rem
		}
		limit = ((limit + minChunk - 1) / minChunk) * minChunk
		if limit > 1<<20 {
			limit = 1 << 20
		}

		req := &tg.UploadGetFileRequest{
			Offset:   off,
			Limit:    int(limit),
			Location: loc,
		}
		req.SetPrecise(true)

		res, err := api.UploadGetFile(ctx, req)
		if err != nil {
			return nil, err
		}

		f, ok := res.(*tg.UploadFile)
		if !ok {
			return nil, fmt.Errorf("意外的分片类型 %T", res)
		}
		if len(f.Bytes) == 0 {
			break
		}
		out = append(out, f.Bytes...)
		off += int64(len(f.Bytes))
		if len(f.Bytes) < int(limit) {
			break
		}
	}

	if int64(len(out)) > max {
		out = out[:max]
	}
	if len(out) == 0 {
		return nil, errors.New("文件为空")
	}
	return out, nil
}

// pickPhotoSize 从一组 PhotoSize 里挑「宽度不超过 target、体积不超过 maxBytes 里最大的那个」；
// 都太大就取体积最小的那个。
func pickPhotoSize(sizes []tg.PhotoSizeClass, target int, maxBytes int64) (string, int, bool) {
	type cand struct {
		typ string
		w   int
		n   int
	}

	var list []cand
	for _, s := range sizes {
		switch v := s.(type) {
		case *tg.PhotoSize:
			list = append(list, cand{v.Type, v.W, v.Size})
		case *tg.PhotoSizeProgressive:
			if len(v.Sizes) == 0 {
				continue
			}
			list = append(list, cand{v.Type, v.W, v.Sizes[len(v.Sizes)-1]})
		}
	}
	if len(list) == 0 {
		return "", 0, false
	}

	var best cand
	found := false
	for _, c := range list {
		if int64(c.n) > maxBytes {
			continue
		}
		if c.w <= target && (!found || c.w > best.w) {
			best = c
			found = true
		}
	}
	if !found {
		// 没有「又小又合适」的，就退一步按宽度挑（忽略体积上限）。
		for _, c := range list {
			if c.w <= target && (!found || c.w > best.w) {
				best = c
				found = true
			}
		}
	}
	if !found {
		best = list[0]
		for _, c := range list {
			if c.w < best.w {
				best = c
			}
		}
	}
	return best.typ, best.n, true
}

// statPreviewFile 校验前端传来的本地路径：必须是存在的普通文件。
func statPreviewFile(p string) (os.FileInfo, error) {
	if p == "" || !filepath.IsAbs(p) {
		return nil, errors.New("path 必须是绝对路径")
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, errors.New("文件不存在")
	}
	if fi.IsDir() {
		return nil, errors.New("这是一个文件夹")
	}
	if fi.Size() > localThumbMaxBytes {
		return nil, errors.New("文件太大，不做预览")
	}
	return fi, nil
}

var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true,
}

var videoExts = map[string]bool{
	".mp4": true, ".m4v": true, ".mov": true, ".webm": true, ".mkv": true,
	".avi": true, ".flv": true, ".ts": true, ".3gp": true,
}

func isImageFile(p string) bool { return imageExts[strings.ToLower(filepath.Ext(p))] }
func isVideoFile(p string) bool { return videoExts[strings.ToLower(filepath.Ext(p))] }

// mediaContentType 直接给出常见媒体的 MIME：Windows 上 mime.TypeByExtension 依赖注册表，
// 有些机器 .mp4/.mkv 查不到，<video> 就会因为类型不对而不放。
func mediaContentType(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".jpg", ".jpeg":
		return mimeJPEG
	case ".png":
		return mimePNG
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".flv":
		return "video/x-flv"
	case ".ts":
		return "video/mp2t"
	case ".3gp":
		return "video/3gpp"
	}
	return ""
}

func isPreviewMedia(p string) bool { return isImageFile(p) || isVideoFile(p) }

// decodeImage 打开并解码图片。
func decodeImage(p string) (image.Image, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// scaleToWidth 等比缩到指定宽度（不放大）。
func scaleToWidth(src image.Image, width int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	if width < 1 {
		width = 1
	}
	if sw <= width {
		return src
	}

	height := int(float64(sh) * float64(width) / float64(sw))
	if height < 1 {
		height = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	return dst
}
