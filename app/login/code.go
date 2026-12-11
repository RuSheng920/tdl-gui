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
	"strings"

	"github.com/fatih/color"
	"github.com/go-faster/errors"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/spf13/viper"

	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/key"
	"github.com/iyear/tdl/pkg/kv"
	"github.com/iyear/tdl/pkg/prompt"
	"github.com/iyear/tdl/pkg/tclient"
)

const (
	phoneQuestion = "Enter your phone number:"
	phoneDefault  = "+86 12345678900"
)

func Code(ctx context.Context) error {
	// Collect the phone number before dialing the first time.
	phone, err := phoneBeforeConnect()
	if err != nil {
		return err
	}

	return CodeWith(ctx, phone, Hooks{})
}

// CodeWith 是 Code 的可回调版本。
//
// phone 非空时直接使用（GUI 从 HTTP 请求里取），为空时保持上游顺序——连接建立
// 后再提示输入；验证码与 2FA 密码全部走 hooks，为 nil 时退回终端提示。
func CodeWith(ctx context.Context, phone string, hooks Hooks) error {
	// Fail fast with a readable message instead of hanging on
	// "Connecting to Telegram..." when the proxy or the network is dead.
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

	c, err := tclient.New(ctx, tclient.Options{
		KV:               kvd,
		Proxy:            viper.GetString(consts.FlagProxy),
		NTP:              viper.GetString(consts.FlagNTP),
		ReconnectTimeout: connectTimeout(),
		UpdateHandler:    nil,
	}, true)
	if err != nil {
		return errors.Wrap(err, "create client")
	}

	color.Yellow("Connecting to Telegram...")
	hooks.status("connecting")

	return connectHint(c.Run(ctx, func(ctx context.Context) error {
		if err := c.Ping(ctx); err != nil {
			return errors.Wrap(err, "ping telegram")
		}

		flow := auth.NewFlow(termAuth{phone: phone, hooks: hooks}, auth.SendCodeOptions{})
		if err := c.Auth().IfNecessary(ctx, flow); err != nil {
			return err
		}

		user, err := c.Self(ctx)
		if err != nil {
			return err
		}

		color.Green("Login successfully! ID: %d, Username: %s", user.ID, user.Username)

		return nil
	}))
}

// phoneBeforeConnect reads the phone number from stdin when it is not a
// terminal. Interactive sessions keep the upstream order (ask after the
// connection is up); TDL_PHONE still works in both modes.
func phoneBeforeConnect() (string, error) {
	if prompt.IsTTY() {
		return "", nil
	}

	phone, err := prompt.String(phoneQuestion, phoneDefault, "TDL_PHONE")
	if err != nil {
		return "", errors.Wrap(err, "read phone number")
	}
	return phone, nil
}

// noSignUp can be embedded to prevent signing up.
type noSignUp struct{}

func (c noSignUp) SignUp(_ context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, errors.New("don't support sign up Telegram account")
}

func (c noSignUp) AcceptTermsOfService(_ context.Context, tos tg.HelpTermsOfService) error {
	return &auth.SignUpRequired{TermsOfService: tos}
}

// termAuth implements authentication via terminal.
type termAuth struct {
	noSignUp
	// phone is already collected before dialing in non-interactive mode.
	phone string
	// hooks 提供可替换的交互实现，零值时全部退回终端提示。
	hooks Hooks
}

func (a termAuth) Phone(ctx context.Context) (string, error) {
	phone := a.phone
	if phone == "" {
		var err error
		if phone, err = a.hooks.phone(ctx); err != nil {
			return "", err
		}
	}

	color.Blue("Sending Code...")
	return strings.TrimSpace(phone), nil
}

func (a termAuth) Password(ctx context.Context) (string, error) {
	a.hooks.status("need_2fa")

	pwd, err := a.hooks.password(ctx)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(pwd), nil
}

func (a termAuth) Code(ctx context.Context, _ *tg.AuthSentCode) (string, error) {
	// 走到这里说明验证码已经由 Telegram 发出（gotd 的 SendCode 已完成）。
	a.hooks.status("code_sent")

	code, err := a.hooks.code(ctx)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(code), nil
}
