// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package consts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// baseLookups 是一份「全部正常、互不干扰」的查找表，测试按需替换其中一项。
func baseLookups(t *testing.T) lookups {
	t.Helper()

	root := t.TempDir()
	return lookups{
		getenv:  func(string) string { return "" },
		exeDir:  func() (string, error) { return filepath.Join(root, "exe"), nil },
		homeDir: func() (string, error) { return filepath.Join(root, "home"), nil },
		mkdirAll: func(p string, _ os.FileMode) error {
			return os.MkdirAll(p, 0o755)
		},
		tempDir: func() string { return filepath.Join(root, "tmp") },
		pid:     4242,
	}
}

// snapshot 备份全部全局变量，测试结束后恢复，避免用例之间互相污染。
func snapshot(t *testing.T) {
	t.Helper()

	home, data, logp, extp, extd := HomeDir, DataDir, LogPath, ExtensionsPath, ExtensionsDataPath
	portable, derr := Portable, DataDirError

	t.Cleanup(func() {
		HomeDir, DataDir, LogPath = home, data, logp
		ExtensionsPath, ExtensionsDataPath = extp, extd
		Portable, DataDirError = portable, derr
	})
}

// dirsExist 断言数据目录及其子目录都已建好。
func dirsExist(t *testing.T, dir string) {
	t.Helper()

	for _, p := range []string{dir, filepath.Join(dir, "extensions"), filepath.Join(dir, "extensions", "data")} {
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			t.Fatalf("目录 %s 应该已建好：err=%v", p, err)
		}
	}
}

// TestDefaultDataDir 走默认分支：%USERPROFILE%\.tdl，且 Portable 为 false。
func TestDefaultDataDir(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	applyLookups(l)

	home, _ := l.homeDir()
	want := filepath.Join(home, ".tdl")
	if DataDir != want {
		t.Fatalf("默认数据目录应为 %s，得到 %s", want, DataDir)
	}
	if Portable {
		t.Fatal("默认位置不该算 portable")
	}
	if DataDirError != "" {
		t.Fatalf("正常路径不该有错误：%q", DataDirError)
	}
	if LogPath != filepath.Join(DataDir, "log") {
		t.Fatalf("LogPath 应在数据目录下：%s", LogPath)
	}
	if ExtensionsDataPath != filepath.Join(ExtensionsPath, "data") {
		t.Fatalf("ExtensionsDataPath 应在 ExtensionsPath 下：%s", ExtensionsDataPath)
	}
	dirsExist(t, DataDir)
}

// TestEnvWinsOverPortableAndHome TDL_DATA_DIR 优先级最高。
func TestEnvWinsOverPortableAndHome(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	exeDir, _ := l.exeDir()
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 两个干扰项都摆上：portable.txt 存在、home 也正常。
	if err := os.WriteFile(filepath.Join(exeDir, PortableMarker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	envDir := filepath.Join(t.TempDir(), "env-data")
	l.getenv = func(name string) string {
		if name == DataDirEnv {
			return envDir
		}
		return ""
	}

	applyLookups(l)

	if DataDir != envDir {
		t.Fatalf("TDL_DATA_DIR 应优先：期望 %s，得到 %s", envDir, DataDir)
	}
	if !Portable {
		t.Fatal("环境变量指定的位置应标记为 portable")
	}
	if DataDirError != "" {
		t.Fatalf("正常路径不该有错误：%q", DataDirError)
	}
	dirsExist(t, DataDir)
}

// TestPortableMarkerWinsOverHome exe 旁边的 portable.txt 优先于 %USERPROFILE%。
func TestPortableMarkerWinsOverHome(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	exeDir, _ := l.exeDir()
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exeDir, PortableMarker), []byte("portable"), 0o644); err != nil {
		t.Fatal(err)
	}

	applyLookups(l)

	want := filepath.Join(exeDir, ".tdl")
	if DataDir != want {
		t.Fatalf("portable.txt 应把数据目录改到 %s，得到 %s", want, DataDir)
	}
	if !Portable {
		t.Fatal("portable.txt 生效时应标记为 portable")
	}
	if DataDirError != "" {
		t.Fatalf("正常路径不该有错误：%q", DataDirError)
	}
	dirsExist(t, DataDir)
}

// TestPortableBuildWinsWithoutMarker 单文件便携版：没有 portable.txt，
// 但二进制里烧了便携标记，数据目录也必须落到 exe 同级 .tdl。
func TestPortableBuildWinsWithoutMarker(t *testing.T) {
	snapshot(t)

	portableBuildMark = "1"
	t.Cleanup(func() { portableBuildMark = "" })

	l := baseLookups(t)
	exeDir, _ := l.exeDir()
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 故意不放 portable.txt：单文件便携版压缩包里只有 exe。
	if _, err := os.Stat(filepath.Join(exeDir, PortableMarker)); !os.IsNotExist(err) {
		t.Fatalf("测试前提：这个目录本来不该有 %s", PortableMarker)
	}

	applyLookups(l)

	want := filepath.Join(exeDir, ".tdl")
	if DataDir != want {
		t.Fatalf("构建期便携标记应把数据目录改到 %s，得到 %s", want, DataDir)
	}
	if !Portable {
		t.Fatal("构建期便携标记生效时应标记为 portable")
	}
	if DataDirError != "" {
		t.Fatalf("正常路径不该有错误：%q", DataDirError)
	}
	dirsExist(t, DataDir)
}

// TestHomeDirFailureDoesNotPanic os.UserHomeDir 失败（USERPROFILE 被清空）时不能 panic。
func TestHomeDirFailureDoesNotPanic(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	l.homeDir = func() (string, error) { return "", errors.New("没有主目录") }

	applyLookups(l) // 关键：不能 panic

	if DataDirError == "" {
		t.Fatal("主目录不可用时必须记录原因")
	}
	if !strings.Contains(DataDirError, "没有主目录") {
		t.Fatalf("DataDirError 应包含原因，得到 %q", DataDirError)
	}
	want := filepath.Join(l.tempDir(), "tdl-4242")
	if DataDir != want {
		t.Fatalf("应退到临时目录 %s，得到 %s", want, DataDir)
	}
	dirsExist(t, DataDir)
}

// TestUnwritableTargetFallsBack 目标位置建不出目录（只读 U 盘、权限被拒）时退到临时目录。
func TestUnwritableTargetFallsBack(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	l.mkdirAll = func(p string, _ os.FileMode) error {
		if strings.Contains(p, "home") {
			return errors.New("拒绝访问")
		}
		return os.MkdirAll(p, 0o755)
	}

	applyLookups(l)

	if DataDirError == "" {
		t.Fatal("目标不可写时必须记录原因")
	}
	if !strings.Contains(DataDirError, "拒绝访问") {
		t.Fatalf("DataDirError 应包含原因，得到 %q", DataDirError)
	}
	want := filepath.Join(l.tempDir(), "tdl-4242")
	if DataDir != want {
		t.Fatalf("应退到临时目录 %s，得到 %s", want, DataDir)
	}
	dirsExist(t, DataDir)
}

// TestFallbackIsWritable 退到临时目录后，数据目录本身必须真的可写。
func TestFallbackIsWritable(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	l.homeDir = func() (string, error) { return "", errors.New("boom") }

	applyLookups(l)

	f := filepath.Join(DataDir, "probe.txt")
	if err := os.WriteFile(f, []byte("ok"), 0o600); err != nil {
		t.Fatalf("降级后的数据目录必须可写：%v", err)
	}
}

// TestEnvDirUnwritableFallsBackToHome TDL_DATA_DIR 指向不可写位置时，
// 不能 panic，也不能把界面带到一个只读目录上。
func TestEnvDirUnwritableFallsBackToHome(t *testing.T) {
	snapshot(t)

	l := baseLookups(t)
	l.getenv = func(string) string { return filepath.Join(t.TempDir(), "readonly") }
	l.mkdirAll = func(p string, _ os.FileMode) error {
		if strings.Contains(p, "readonly") {
			return errors.New("拒绝访问")
		}
		return os.MkdirAll(p, 0o755)
	}

	applyLookups(l)

	home, _ := l.homeDir()
	want := filepath.Join(home, ".tdl")
	if DataDir != want {
		t.Fatalf("环境变量失效时应退到 home：期望 %s，得到 %s", want, DataDir)
	}
	if Portable {
		t.Fatal("退到 home 后不该算 portable")
	}
	if DataDirError == "" {
		t.Fatal("环境变量没生效必须记录原因")
	}
}

// TestInitIdempotent Init 可以重复调用（测试与运行期都可能再调一次）。
func TestInitIdempotent(t *testing.T) {
	snapshot(t)

	Init()
	first := DataDir
	Init()

	if DataDir != first {
		t.Fatalf("重复 Init 不该换数据目录：%s → %s", first, DataDir)
	}
	if DataDirError != "" {
		t.Fatalf("当前环境应能正常建目录：%q", DataDirError)
	}
	dirsExist(t, DataDir)
}
