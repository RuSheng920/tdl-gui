// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) 2026 RuSheng920 — changes for the tdl-gui fork.
//
// Modified by RuSheng920 in 2026 for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point 70c561c).
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package consts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DataDirEnv 是覆盖数据目录的环境变量（绿色版/开发机/CI 用）。
	DataDirEnv = "TDL_DATA_DIR"

	// PortableMarker 是「绿色版」标记文件：放在 exe 同目录下，
	// 存在即把数据目录改到 <exeDir>/.tdl，整个程序不再往用户目录写任何东西。
	PortableMarker = "portable.txt"

	// dataDirName 是数据目录名。
	dataDirName = ".tdl"
)

// lookups 把「读环境变量 / 找 exe / 找 home / 建目录 / 找临时目录」抽出来，
// 这样测试可以注入失败分支——真实机器上很难造出一个只读的 home。
type lookups struct {
	getenv   func(string) string
	exeDir   func() (string, error)
	homeDir  func() (string, error)
	mkdirAll func(string, os.FileMode) error
	tempDir  func() string
	pid      int
}

func init() { Init() }

// Init 解析并创建数据目录，写好 HomeDir / DataDir / LogPath / Extensions* 等全部全局变量。
//
// 解析顺序：
//  1. 环境变量 TDL_DATA_DIR；
//  2. exe 同目录下的 portable.txt → <exeDir>/.tdl；
//  3. %USERPROFILE%\.tdl（原行为）。
//
// 任何一步失败都不会 panic（以前这里是 init() 里 panic，双击 tdl-gui.exe 只会
// 「点了没反应」）：按顺序继续往下试，全都不行就退到 os.TempDir()/tdl-<pid>，
// 并把原因写进 DataDirError，由调用方落到 gui.log 和 /api/state 里。
//
// 仍然保留在 init() 里，是因为 cmd/root.go 用包级变量
// （defaultBoltPath = filepath.Join(consts.DataDir, "data")）读它，
// 改成显式调用就得动 main.go 与所有子命令。
func Init() { applyLookups(defaultLookups()) }

func defaultLookups() lookups {
	return lookups{
		getenv: os.Getenv,
		exeDir: func() (string, error) {
			exe, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.Dir(exe), nil
		},
		homeDir:  os.UserHomeDir,
		mkdirAll: os.MkdirAll,
		tempDir:  os.TempDir,
		pid:      os.Getpid(),
	}
}

// applyLookups 解析一次并覆盖全部全局变量。
func applyLookups(l lookups) {
	if home, err := l.homeDir(); err == nil {
		HomeDir = home
	} else {
		HomeDir = ""
	}

	dir, portable, why := resolveDataDir(l)

	DataDir = dir
	Portable = portable
	LogPath = filepath.Join(dir, "log")
	ExtensionsPath = filepath.Join(dir, "extensions")
	ExtensionsDataPath = filepath.Join(ExtensionsPath, "data")
	DataDirError = why
}

// resolveDataDir 按 TDL_DATA_DIR → portable.txt → %USERPROFILE%\.tdl 挑一个可写的数据目录。
//
// 返回 (目录, 是否非默认位置, 失败原因)。只要有任何一步失败，why 就非空——
// 即使最后落到了能用的目录，也要让用户知道「你指定的那个没生效」。
func resolveDataDir(l lookups) (dir string, portable bool, why string) {
	var reasons []string

	try := func(candidate string, isPortable bool) (string, bool) {
		if candidate == "" {
			return "", false
		}
		if err := ensureDirs(candidate, l); err != nil {
			reasons = append(reasons, fmt.Sprintf("%s 不可用：%v", candidate, err))
			return "", false
		}
		return candidate, isPortable
	}

	if v := strings.TrimSpace(l.getenv(DataDirEnv)); v != "" {
		if d, p := try(v, true); d != "" {
			return d, p, strings.Join(reasons, "；")
		}
	} else if d, p := try(portableCandidate(l, &reasons), true); d != "" {
		return d, p, strings.Join(reasons, "；")
	}

	if home, err := l.homeDir(); err == nil {
		if d, p := try(filepath.Join(home, dataDirName), false); d != "" {
			return d, p, strings.Join(reasons, "；")
		}
	} else {
		reasons = append(reasons, fmt.Sprintf("无法确定用户主目录：%v", err))
	}

	// 全部候选都不可用：退到临时目录，保证程序还能起来（写不进也要给出路径，
	// 后续每一步写文件失败时会各自报错，而不是在这里静默退出）。
	fallback := filepath.Join(l.tempDir(), fmt.Sprintf("tdl-%d", l.pid))
	if err := ensureDirs(fallback, l); err != nil {
		reasons = append(reasons, fmt.Sprintf("临时目录 %s 也不可用：%v", fallback, err))
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "没有可用的数据目录")
	}
	return fallback, true, strings.Join(reasons, "；")
}

// portableCandidate 返回 <exeDir>/.tdl，以下任一成立时生效：
//   - exe 旁边有 portable.txt（老绿色版布局）；
//   - 本二进制是构建期注入的便携版（单文件便携版，压缩包里只有 exe）。
//
// 单文件便携版必须认第二种：用户解压出来只有一个 exe，没地方放标记文件。
func portableCandidate(l lookups, reasons *[]string) string {
	exeDir, err := l.exeDir()
	if err != nil {
		*reasons = append(*reasons, fmt.Sprintf("无法定位程序所在目录：%v", err))
		return ""
	}
	if !PortableBuild() {
		if _, err := os.Stat(filepath.Join(exeDir, PortableMarker)); err != nil {
			return ""
		}
	}
	return filepath.Join(exeDir, dataDirName)
}

// ensureDirs 建好数据目录及其子目录。
func ensureDirs(dir string, l lookups) error {
	for _, p := range []string{
		dir,
		filepath.Join(dir, "extensions"),
		filepath.Join(dir, "extensions", "data"),
	} {
		if err := l.mkdirAll(p, 0o755); err != nil {
			return err
		}
	}
	return nil
}
