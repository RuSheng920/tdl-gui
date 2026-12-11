// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package login

import (
	"context"
	"fmt"
	"strings"

	"github.com/fatih/color"
	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/jedib0t/go-pretty/v6/text"
	"github.com/skip2/go-qrcode"
	"github.com/spf13/viper"

	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/key"
	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/prompt"
	"github.com/iyear/tdl/pkg/tclient"
)

// Hooks 是登录流程的可替换交互点：终端实现把二维码画在屏幕上、用 prompt
// 读密码；GUI 实现把二维码推给浏览器、从 HTTP 请求里取输入。
//
// 除 OnURL/OnStatus 外，其余字段为 nil 时一律退回终端行为。QR()/Code() 用
// 零值 Hooks 调用 QRWith/CodeWith，因此 CLI 行为与上游逐字一致。
type Hooks struct {
	// OnURL 每次拿到新的登录令牌时回调，内容是二维码文本
	// （tg://login?token=...），令牌过期刷新时会再次回调。
	OnURL func(url string)
	// OnStatus 回调阶段变化：connecting / waiting / need_2fa / code_sent。
	OnStatus func(stage string)
	// Password 仅在需要两步验证（2FA）时调用。
	Password func(ctx context.Context) (string, error)
	// Phone / Code 仅供 code 登录使用，为 nil 时走终端提示。
	Phone func(ctx context.Context) (string, error)
	Code  func(ctx context.Context) (string, error)

	// clear 是终端专用：二维码画完后擦掉。GUI 不设置。
	clear func()
}

func (h Hooks) status(stage string) {
	if h.OnStatus != nil {
		h.OnStatus(stage)
	}
}

func (h Hooks) password(ctx context.Context) (string, error) {
	if h.Password != nil {
		return h.Password(ctx)
	}
	return prompt.Password("Enter 2FA Password:", "TDL_PASSCODE")
}

func (h Hooks) phone(ctx context.Context) (string, error) {
	if h.Phone != nil {
		return h.Phone(ctx)
	}
	return prompt.String(phoneQuestion, phoneDefault, "TDL_PHONE")
}

func (h Hooks) code(ctx context.Context) (string, error) {
	if h.Code != nil {
		return h.Code(ctx)
	}
	return prompt.String("Enter Code:", "", "TDL_CODE")
}

// QR 用终端交互完成二维码登录。
func QR(ctx context.Context) error {
	var lines int

	hooks := Hooks{
		OnURL: func(u string) {
			qr, err := qrcode.New(u, qrcode.Medium)
			if err != nil {
				// 令牌来自 gotd，正常不会失败；失败时只是少画一次二维码，
				// 下一次刷新仍然会重画，所以不打断登录。
				return
			}
			code := qr.ToSmallString(false)
			lines = strings.Count(code, "\n")

			fmt.Print(code)
			fmt.Print(strings.Repeat(text.CursorUp.Sprint(), lines))
		},
		clear: func() {
			out := &strings.Builder{}
			for i := 0; i < lines; i++ {
				out.WriteString(text.EraseLine.Sprint())
				out.WriteString(text.CursorDown.Sprint())
			}
			out.WriteString(text.CursorUp.Sprintn(lines))
			fmt.Print(out.String())
		},
	}

	return QRWith(ctx, hooks)
}

// QRWith 是 QR 的可回调版本，GUI 通过 Hooks 渲染二维码并收集 2FA 密码。
func QRWith(ctx context.Context, hooks Hooks) error {
	// See Code: prove reachability first, otherwise the QR code never arrives
	// and the screen just sits on "Connecting to Telegram...".
	if err := preflight(ctx); err != nil {
		return err
	}

	kvd, err := kv.From(ctx).Open(viper.GetString(consts.FlagNamespace))
	if err != nil {
		return errors.Wrap(err, "open kv")
	}

	if err = kvd.Set(ctx, key.App(), []byte(tclient.AppDesktop)); err != nil {
		return errors.Wrap(err, "set app")
	}

	d := tg.NewUpdateDispatcher()

	c, err := tclient.New(ctx, tclient.Options{
		KV:               kvd,
		Proxy:            viper.GetString(consts.FlagProxy),
		NTP:              viper.GetString(consts.FlagNTP),
		ReconnectTimeout: connectTimeout(),
		UpdateHandler:    d,
	}, true)
	if err != nil {
		return errors.Wrap(err, "create client")
	}

	color.Yellow("Connecting to Telegram...")
	hooks.status("connecting")

	return connectHint(c.Run(ctx, func(ctx context.Context) error {
		color.Blue("Scan QR code with your Telegram app...")
		hooks.status("waiting")

		_, err = c.QR().Auth(ctx, qrlogin.OnLoginToken(d), func(ctx context.Context, token qrlogin.Token) error {
			if hooks.OnURL != nil {
				hooks.OnURL(token.URL())
			}
			return nil
		})

		// clear qrcode
		if hooks.clear != nil {
			hooks.clear()
		}

		if err != nil {
			// https://core.telegram.org/api/auth#2fa
			if !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
				return errors.Wrap(err, "qr auth")
			}

			hooks.status("need_2fa")

			pwd, perr := hooks.password(ctx)
			if perr != nil {
				return errors.Wrap(perr, "2fa password")
			}

			if _, err = c.Auth().Password(ctx, pwd); err != nil {
				return errors.Wrap(err, "2fa auth")
			}
		}

		user, err := c.Self(ctx)
		if err != nil {
			return errors.Wrap(err, "get self")
		}

		fmt.Print(text.EraseLine.Sprint())
		color.Green("Login successfully! ID: %d, Username: %s", user.ID, user.Username)
		return nil
	}))
}
