// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package gui

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
	"go.uber.org/zap"

	"github.com/iyear/tdl/app/login"
)

const (
	// passwordTimeout 是等待用户输入 2FA 密码的上限。
	passwordTimeout = 5 * time.Minute
	// inputTimeout 是等待验证码/手机号输入的上限。
	inputTimeout = 5 * time.Minute
)

// loginEvent 是 SSE login 事件的载荷。
type loginEvent struct {
	Stage string    `json:"stage"`
	QRPng string    `json:"qrPng,omitempty"`
	QRURL string    `json:"qrUrl,omitempty"`
	User  *UserInfo `json:"user,omitempty"`
	Error string    `json:"error,omitempty"`
}

// loginFlow 把 app/login 的回调式登录接到 HTTP + SSE 上。
//
// 整个流程跑在一个 goroutine 里（gotd 的 client 不能并发 Run），
// 密码/验证码通过 channel 从 HTTP handler 递进来。
type loginFlow struct {
	app *App
	log *zap.Logger

	mu     sync.Mutex
	cancel context.CancelFunc
	stage  string
	pwd    chan string
	code   chan string
}

func newLoginFlow(a *App) *loginFlow {
	return &loginFlow{app: a, log: a.log.Named("login")}
}

func (l *loginFlow) emit(ev loginEvent) {
	l.mu.Lock()
	if ev.Stage != "" {
		l.stage = ev.Stage
	}
	l.mu.Unlock()

	if ev.Stage == "error" {
		l.log.Warn("登录失败", zap.String("error", ev.Error))
	}

	l.app.hub.broadcast("login", ev)
}

// start 开始一次登录。kind 为 "qr" 或 "code"。
func (l *loginFlow) start(kind, phone string) error {
	l.mu.Lock()
	if l.cancel != nil {
		l.mu.Unlock()
		return fmt.Errorf("已有登录流程正在进行")
	}

	ctx, cancel := context.WithCancel(l.app.ctx)
	l.cancel = cancel
	l.pwd = make(chan string, 1)
	l.code = make(chan string, 1)
	l.mu.Unlock()

	// 同一个 session 不能被两个客户端同时跑
	l.app.sess.suspend()

	go l.run(ctx, kind, phone)
	return nil
}

func (l *loginFlow) run(ctx context.Context, kind, phone string) {
	defer func() {
		l.mu.Lock()
		cancel := l.cancel
		l.cancel = nil
		l.stage = ""
		l.pwd = nil
		l.code = nil
		l.mu.Unlock()

		if cancel != nil {
			cancel()
		}
	}()

	hooks := login.Hooks{
		OnURL:    l.onURL,
		OnStatus: func(stage string) { l.emit(loginEvent{Stage: stage}) },
		Password: l.waitPassword,
		Phone: func(context.Context) (string, error) {
			if strings.TrimSpace(phone) == "" {
				return "", fmt.Errorf("手机号不能为空")
			}
			return phone, nil
		},
		Code: l.waitCode,
	}

	var err error
	switch kind {
	case "qr":
		err = login.QRWith(ctx, hooks)
	case "code":
		err = login.CodeWith(ctx, phone, hooks)
	default:
		err = fmt.Errorf("不支持的登录方式: %s", kind)
	}

	if err != nil {
		if ctx.Err() != nil {
			l.emit(loginEvent{Stage: "error", Error: "登录已取消"})
			return
		}
		l.emit(loginEvent{Stage: "error", Error: humanLoginErr(err)})
		return
	}

	// 登录成功后恢复主会话，把用户信息一起放进 done 事件
	l.app.sess.Restart()

	user := l.waitUser(10 * time.Second)
	l.emit(loginEvent{Stage: "done", User: user})
	l.app.hub.broadcast("toast", toast{Kind: "success", Msg: "登录成功"})
}

// waitUser 等主会话连上并拿到用户信息（最多 d）。
func (l *loginFlow) waitUser(d time.Duration) *UserInfo {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if snap := l.app.sess.Snapshot(); snap.LoggedIn && snap.User != nil {
			return snap.User
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

// onURL 把登录令牌画成二维码 PNG 后推给前端。
func (l *loginFlow) onURL(url string) {
	png := ""
	if qr, err := qrcode.New(url, qrcode.Medium); err == nil {
		if b, err := qr.PNG(512); err == nil {
			png = "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)
		}
	} else {
		l.log.Warn("生成二维码失败", zap.Error(err))
	}

	l.emit(loginEvent{Stage: "qr", QRPng: png, QRURL: url})
}

func (l *loginFlow) waitPassword(ctx context.Context) (string, error) {
	l.mu.Lock()
	ch := l.pwd
	l.mu.Unlock()

	if ch == nil {
		return "", fmt.Errorf("登录流程已结束")
	}

	select {
	case pwd := <-ch:
		if strings.TrimSpace(pwd) == "" {
			return "", fmt.Errorf("两步验证密码不能为空")
		}
		return pwd, nil
	case <-time.After(passwordTimeout):
		return "", fmt.Errorf("等待两步验证密码超时（5 分钟），请重新登录")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (l *loginFlow) waitCode(ctx context.Context) (string, error) {
	l.mu.Lock()
	ch := l.code
	l.mu.Unlock()

	if ch == nil {
		return "", fmt.Errorf("登录流程已结束")
	}

	select {
	case code := <-ch:
		if strings.TrimSpace(code) == "" {
			return "", fmt.Errorf("验证码不能为空")
		}
		return code, nil
	case <-time.After(inputTimeout):
		return "", fmt.Errorf("等待验证码超时（5 分钟），请重新登录")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// handleLoginQR 处理 POST /api/login/qr。
func (a *App) handleLoginQR(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	if a.sess.Snapshot().LoggedIn {
		writeError(w, http.StatusConflict, "已登录，如需换号请先退出当前账号")
		return
	}

	if err := a.login.start("qr", ""); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"started": true})
}

// handleLoginQRPassword 处理 POST /api/login/qr/password。
func (a *App) handleLoginQRPassword(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Password string `json:"password"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := a.login.deliverPassword(req.Password); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleLoginCode 处理 POST /api/login/code，发出验证码登录流程。
func (a *App) handleLoginCode(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	phone := strings.TrimSpace(strings.ReplaceAll(req.Phone, " ", ""))
	if phone == "" {
		writeError(w, http.StatusBadRequest, "请填写手机号（带国家码，例如 +8613800000000）")
		return
	}
	if !strings.HasPrefix(phone, "+") {
		writeError(w, http.StatusBadRequest, "手机号需要带国家码，例如 +8613800000000")
		return
	}

	if a.sess.Snapshot().LoggedIn {
		writeError(w, http.StatusConflict, "已登录，如需换号请先退出当前账号")
		return
	}

	if err := a.login.start("code", phone); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
}

// handleLoginCodeVerify 处理 POST /api/login/code/verify。
func (a *App) handleLoginCodeVerify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.TrimSpace(req.Code) == "" {
		writeError(w, http.StatusBadRequest, "验证码不能为空")
		return
	}

	// 同时递密码：有些账号在验证码之后立刻要 2FA
	if req.Password != "" {
		_ = a.login.deliverPassword(req.Password)
	}

	if err := a.login.deliverCode(req.Code); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleLoginDesktop 处理 POST /api/login/desktop（v1 不提供入口）。
func (a *App) handleLoginDesktop(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	writeError(w, http.StatusNotImplemented, "暂不支持导入桌面版会话，请使用二维码或验证码登录")
}

// handleLogout 处理 POST /api/login/logout。
func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	if err := a.sess.Logout(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (l *loginFlow) deliverPassword(pwd string) error {
	l.mu.Lock()
	ch := l.pwd
	l.mu.Unlock()

	if ch == nil {
		return fmt.Errorf("当前没有等待两步验证密码的登录流程")
	}

	select {
	case ch <- pwd:
		return nil
	default:
		return fmt.Errorf("密码已提交，等待处理")
	}
}

func (l *loginFlow) deliverCode(code string) error {
	l.mu.Lock()
	ch := l.code
	l.mu.Unlock()

	if ch == nil {
		return fmt.Errorf("当前没有等待验证码的登录流程")
	}

	select {
	case ch <- code:
		return nil
	default:
		return fmt.Errorf("验证码已提交，等待处理")
	}
}

// humanLoginErr 把 gotd 的英文错误翻译成界面能直接显示的中文。
func humanLoginErr(err error) string {
	msg := err.Error()

	switch {
	case strings.Contains(msg, "SESSION_PASSWORD_NEEDED"):
		return "该账号已开启两步验证，请输入 2FA 密码"
	case strings.Contains(msg, "PHONE_NUMBER_INVALID"):
		return "手机号格式不对，请带国家码（例如 +8613800000000）"
	case strings.Contains(msg, "PHONE_NUMBER_BANNED"):
		return "该手机号已被 Telegram 封禁"
	case strings.Contains(msg, "PHONE_CODE_INVALID"):
		return "验证码不正确"
	case strings.Contains(msg, "PHONE_CODE_EXPIRED"):
		return "验证码已过期，请重新发送"
	case strings.Contains(msg, "PASSWORD_HASH_INVALID"):
		return "两步验证密码不正确"
	case strings.Contains(msg, "FLOOD_WAIT"):
		return "操作过于频繁，请稍后再试：" + msg
	case strings.Contains(msg, "AUTH_KEY_UNREGISTERED"), strings.Contains(msg, "SESSION_REVOKED"):
		return "会话已失效，请重新登录"
	case strings.Contains(msg, "context deadline exceeded"):
		return "连接 Telegram 超时，请检查网络或代理设置"
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "connection refused"):
		return "无法连接 Telegram，请检查网络或代理设置"
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "unreachable"),
		strings.Contains(msg, "timeout"), strings.Contains(msg, "EOF"):
		return "连不上 Telegram 服务器（" + msg + "）：请检查网络、代理设置或系统防火墙"
	}

	return msg
}

// toast 是 SSE toast 事件的载荷。
type toast struct {
	Kind string `json:"kind"`
	Msg  string `json:"msg"`
}
