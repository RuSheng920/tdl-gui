// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package prompt provides terminal prompts that keep working when stdin is not
// a real TTY (e.g. when tdl is driven by an Android GUI wrapper through pipes).
//
// Resolution order for every question:
//  1. a non-empty environment variable (optional, per-question),
//  2. a plain line read from stdin when stdin is not a character device,
//  3. the regular interactive survey prompt.
package prompt

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/AlecAivazis/survey/v2"
	"golang.org/x/term"
)

// stdinReader buffers stdin across questions, so a wrapper that writes two
// answers in one burst does not lose the second one. It is re-created when
// os.Stdin is replaced (tests do that), which keeps the buffer in sync with
// the descriptor it was reading from.
var (
	stdinMu     sync.Mutex
	stdinReader *bufio.Reader
	stdinFile   *os.File
)

func reader() *bufio.Reader {
	stdinMu.Lock()
	defer stdinMu.Unlock()

	if stdinReader == nil || stdinFile != os.Stdin {
		stdinReader = bufio.NewReader(os.Stdin)
		stdinFile = os.Stdin
	}
	return stdinReader
}

// IsTTY reports whether stdin is a real terminal.
//
// A plain `fi.Mode()&os.ModeCharDevice != 0` check is not enough: /dev/null is a
// character device too, and an Android wrapper that spawns tdl with its stdin on
// /dev/null would then be sent to survey, which cannot read from it and fails
// with an opaque terminal error. term.IsTerminal asks the kernel (TCGETS), so
// pipes, files, sockets and /dev/null are all treated as non-interactive.
func IsTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func env(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// readLine prints the question and reads a single line from stdin.
func readLine(message string) (string, error) {
	fmt.Fprintf(os.Stdout, "%s ", message)
	line, err := reader().ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// String asks for a plain string. Environment names are optional overrides.
func String(message, def string, envKeys ...string) (string, error) {
	if v := env(envKeys...); v != "" {
		return v, nil
	}

	if !IsTTY() {
		v, err := readLine(message)
		if err != nil {
			if err == io.EOF {
				return "", fmt.Errorf("no input provided for %q (stdin closed)", strings.TrimSuffix(message, ":"))
			}
			return "", err
		}
		if v == "" {
			v = strings.TrimSpace(def)
		}
		if v == "" {
			return "", fmt.Errorf("no input provided for %q", strings.TrimSuffix(message, ":"))
		}
		return v, nil
	}

	out := ""
	if err := survey.AskOne(&survey.Input{Message: message, Default: def}, &out,
		survey.WithValidator(survey.Required)); err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Password asks for a secret. Environment names are optional overrides.
func Password(message string, envKeys ...string) (string, error) {
	if v := env(envKeys...); v != "" {
		return v, nil
	}

	if !IsTTY() {
		v, err := readLine(message)
		if err != nil {
			if err == io.EOF {
				return "", fmt.Errorf("no input provided for %q (stdin closed)", strings.TrimSuffix(message, ":"))
			}
			return "", err
		}
		if v == "" {
			return "", fmt.Errorf("no input provided for %q", strings.TrimSuffix(message, ":"))
		}
		return v, nil
	}

	out := ""
	if err := survey.AskOne(&survey.Password{Message: message}, &out,
		survey.WithValidator(survey.Required)); err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Confirm asks a yes/no question. Without a TTY the default is used so that
// scripted/one-shot runs never block forever.
func Confirm(message string, def bool, envKeys ...string) (bool, error) {
	if v := strings.ToLower(env(envKeys...)); v != "" {
		switch v {
		case "y", "yes", "1", "true", "ok":
			return true, nil
		case "n", "no", "0", "false":
			return false, nil
		}
	}

	if !IsTTY() {
		suffix := " [y/N] "
		if def {
			suffix = " [Y/n] "
		}
		v, err := readLine(message + suffix)
		if err != nil && v == "" {
			return def, nil
		}
		switch strings.ToLower(v) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			return def, nil
		}
	}

	out := def
	if err := survey.AskOne(&survey.Confirm{Message: message, Default: def}, &out); err != nil {
		return false, err
	}
	return out, nil
}
