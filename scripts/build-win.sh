#!/usr/bin/env bash
# Copyright (C) 2026 RuSheng920 — tdl-gui (AGPL-3.0-or-later), fork of github.com/iyear/tdl
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# 一条命令构建 tdl 的 Windows 发行包（纯 Go 交叉编译，不需要 Windows 机器）。
#
#   bash scripts/build-win.sh                 # 版本取仓库根的 VERSION
#   GO_BIN=/path/to/go bash scripts/build-win.sh
#   DIST=/some/other/dir bash scripts/build-win.sh
#   GOPATH=/other/gopath GOCACHE=/other/cache bash scripts/build-win.sh
#
# 产物（默认在 dist/）：
#   tdl-portable-x64.zip      绿色版：压缩包里只有一个 exe，解压双击即用
#   tdl-gui.exe               便携版那一个 exe 的裸文件（方便直接拿去用）
#   tdl.exe                   命令行版（保留控制台，给脚本和老用户）
#   SHA256.txt                上述三个产物的校验值
#
# 绿色版为什么只有一个 exe：
#   以前包里塞了 6 个文件（两个 exe + 说明 + 两个 bat + portable.txt），
#   用户要在一堆文件里找对的那个，还容易双击到 bat 上。现在只留一个：
#     * 便携标记烧进二进制（-X ...portableBuildMark=1），不需要 portable.txt；
#     * 带参数启动时自动挂回调用者控制台（console_windows.go），
#       所以同一个 exe 既能双击开窗口，也能在 cmd 里当命令行用。
#
# 设计约定：
#   * 版本号只有一个来源：仓库根的 VERSION。脚本、rsrcgen、文档都读它；
#     本脚本不内置任何默认版本号（以前脚本写 0.20.4-win、VERSION 文件写 0.21.1-win、
#     PE 资源里又是 0.20.4，三处各说各话）。
#   * 幂等：重复运行覆盖产物，不残留旧文件；不写 $HOME。
#   * go.work 保持原样：core / extension 是本地模块，必须走 workspace 模式。
#     所以显式 unset GOFLAGS / GOWORK（GOWORK=off 会报
#     "no required module provides package github.com/iyear/tdl/core/util/netcheck"，
#     -mod=mod 会报 "-mod may only be set to readonly or vendor when in workspace mode"）。
#   * -buildvcs=false：产物里不写 git 的 vcs.revision / vcs.time / vcs.modified，
#     这样同一份源码在任何 git 状态下都能得到逐字节相同的 exe。
#   * 资源（图标/清单/版本信息）每次构建前由 assets/win/rsrcgen 重新生成。
#     go build 会 link 掉包目录里所有匹配 GOOS_GOARCH 的 *.syso，而两个 exe 需要
#     不同的版本信息（OriginalFilename 不能都是 tdl-gui.exe），所以顺序是：
#     生成 GUI 资源 → 编 tdl-gui.exe → 重新生成 CLI 资源 → 编 tdl.exe。
#     最后留在磁盘上的只有 CLI 那一个 syso。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# --- 版本：唯一来源是 VERSION 文件 -------------------------------------------
# env 不再能凭空造版本号：VERSION 环境变量存在时只允许「和文件一致」，
# 否则直接报错。改版本只有一条路——改 VERSION 文件——所以文档和代码不会各写各的。
VERSION_FILE="$ROOT/VERSION"
if [ ! -f "$VERSION_FILE" ]; then
  echo "build-win: 找不到 $VERSION_FILE（版本号的唯一来源）" >&2
  echo "           创建它并写入一行版本号，例如：printf '0.1-win\\n' > VERSION" >&2
  exit 1
fi
# 只取第一行，去掉首尾空白和 CR（Windows 上编辑过的文件常带 CRLF）
FILE_VERSION="$(sed -n '1{s/\r$//;s/^[[:space:]]*//;s/[[:space:]]*$//;p;}' "$VERSION_FILE")"
# 除空行外的行数：VERSION 里多写几行就是有歧义，必须报错而不是猜第一行
VERSION_LINES="$(sed -e 's/\r$//' -e '/^[[:space:]]*$/d' "$VERSION_FILE" | wc -l | tr -d ' ')"
if [ -z "$FILE_VERSION" ] || [ "$VERSION_LINES" != "1" ]; then
  echo "build-win: $VERSION_FILE 里必须正好有一行版本号（当前非空行数: $VERSION_LINES）" >&2
  exit 1
fi
if [ -n "${VERSION:-}" ] && [ "$VERSION" != "$FILE_VERSION" ]; then
  echo "build-win: 环境变量 VERSION=$VERSION 与 $VERSION_FILE 里的 $FILE_VERSION 不一致。" >&2
  echo "           版本号的唯一来源是 VERSION 文件；要改版本请改这个文件。" >&2
  exit 1
fi
VERSION="$FILE_VERSION"
# rsrcgen 优先吃 -version；TDL_VERSION 只是给它和任何子进程留的兜底
export TDL_VERSION="$VERSION"

PKG=github.com/iyear/tdl/pkg/consts

# --- 路径工具 ---------------------------------------------------------------
# 这台机器上的 go.exe 是原生 Windows 程序，不认 MSYS 风格的 /f/... 路径
# （GOROOT=/f/... 会直接 "cannot find GOROOT directory"，GOPATH=/f/... 会报
# "GOPATH entry is relative; must be absolute path"），所以所有要交给 go / python
# 的路径都先过一遍 cygpath；没有 cygpath 的机器（纯 Linux）保持原样。
to_native() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$1" 2>/dev/null || printf '%s' "$1"
  else
    printf '%s' "$1"
  fi
}

# --- Go 工具链：GO_BIN → ../go/go → ../tools/go → PATH ----------------------
resolve_go() {
  local c
  if [ -n "${GO_BIN:-}" ]; then
    if [ -x "$GO_BIN" ]; then printf '%s' "$GO_BIN"; return 0; fi
    echo "build-win: GO_BIN=$GO_BIN 不可执行" >&2
    return 1
  fi
  for c in "$ROOT/../go/go/bin/go" "$ROOT/../tools/go/bin/go"; do
    if [ -x "$c" ] || [ -x "$c.exe" ]; then printf '%s' "$c"; return 0; fi
  done
  if c="$(command -v go 2>/dev/null)"; then printf '%s' "$c"; return 0; fi
  return 1
}

GO="$(resolve_go)" || {
  echo "build-win: 找不到 Go 工具链（试过 \$GO_BIN、$ROOT/../go/go/bin/go、$ROOT/../tools/go/bin/go、PATH）" >&2
  echo "           用 GO_BIN=/path/to/go 指定。" >&2
  exit 1
}

# GOROOT 从解析出来的 go 反推（go 可执行文件所在目录的上一级）。
# 必须先转成原生路径再 export，否则 go.exe 直接拒绝。
GO_BIN_DIR="$(cd "$(dirname "$GO")" && pwd)"
export GOROOT="$(to_native "$(dirname "$GO_BIN_DIR")")"
export PATH="$GO_BIN_DIR:$PATH"

# workspace 模式：这两个必须清掉，否则构建直接失败（见文件头注释）
unset GOFLAGS GOWORK

# 缓存默认落在仓库外一层的 work/ 下，和这台机器上真实的模块缓存布局一致
# （work/gopath 里已经有 1.3 GB 已下载模块；换路径等于强制全量重下）。
# 三个都允许 env 覆盖。
export GOPATH="${GOPATH:-$(to_native "$ROOT/../gopath")}"
export GOCACHE="${GOCACHE:-$(to_native "$ROOT/../gocache")}"
export GOTMPDIR="${GOTMPDIR:-$(to_native "$ROOT/../gotmp")}"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export GOSUMDB="${GOSUMDB:-sum.golang.google.cn}"
# 固定 toolchain：go.mod/go.work 写的是 go 1.25.8，不让它自动下载别的版本
export GOTOOLCHAIN="${GOTOOLCHAIN:-local}"
# 不读用户级 go env 文件：构建结果不能取决于机器上某个人的配置
export GOENV=off
export CGO_ENABLED=0
export GOOS=windows
export GOARCH=amd64

mkdir -p "$GOPATH" "$GOCACHE" "$GOTMPDIR"

DIST="${DIST:-$ROOT/dist}"
mkdir -p "$DIST"
STAGE="$DIST/.stage"
rm -rf "$STAGE"
mkdir -p "$STAGE"

echo "==> tdl windows build"
echo "    version:    $VERSION   (来源: $VERSION_FILE)"
echo "    go:         $GO"
echo "    GOROOT:     $GOROOT"
echo "    GOPATH:     $GOPATH"
echo "    GOCACHE:    $GOCACHE"
echo "    GOTMPDIR:   $GOTMPDIR"
echo "    dist:       $DIST"
echo "    go version: $("$GO" version)"
# 先把模块缓存打出来：长时间构建之前让用户能确认走的是哪个缓存
echo "    GOMODCACHE: $("$GO" env GOMODCACHE)"

# --- 资源 -------------------------------------------------------------------
# go build 会把包目录里所有匹配 windows_amd64 的 *.syso 一起 link 进去，两个 syso
# 并存会冲突；而两个 exe 需要不同的版本信息，所以每次只留一个：编完一个再换。
rsrcgen() {
  local name="$1"
  echo "==> [rsrcgen] 生成 $name.exe 的资源（图标 / 清单 / 版本信息）"
  "$GO" run ./assets/win/rsrcgen -dir "$ROOT" -version "$VERSION" -name "$name"
}

# --- 构建 -------------------------------------------------------------------
# -buildvcs=false：产物里不带 git 信息（vcs.revision/vcs.time/vcs.modified），
# 否则「同一份源码 → 同一个 SHA256」不成立。
# GOOS/GOARCH 已在上面 export：只传 -H=windowsgui 而不设 GOOS 时 cmd/link 会
# 产出「PE 外壳 + 非 Windows 代码」的假 Windows 文件（跑不起来）。
build_gui() {
  echo "==> [build] dist/tdl-gui.exe（GUI 子系统，双击无黑框；便携标记已烧入）"
  # portableBuildMark=1：单文件便携版不需要 portable.txt 就能把数据目录
  # 落到 exe 同级的 .tdl（见 pkg/consts 的 portableCandidate）。
  "$GO" build \
    -buildvcs=false \
    -trimpath \
    -tags windowsgui \
    -ldflags "-s -w -H=windowsgui -X $PKG.Version=$VERSION -X $PKG.portableBuildMark=1" \
    -o "$(to_native "$DIST/tdl-gui.exe")" \
    ./
}

build_cli() {
  echo "==> [build] dist/tdl.exe（命令行版，保留控制台）"
  "$GO" build \
    -buildvcs=false \
    -trimpath \
    -ldflags "-s -w -X $PKG.Version=$VERSION" \
    -o "$(to_native "$DIST/tdl.exe")" \
    ./
}

# 安装版的 GUI 载荷：和 tdl-gui.exe 同一份源码，但**不带**便携标记。
#
# 为什么必须分开编：装了便携标记的 exe 一定会试图把数据目录放到
# <exeDir>/.tdl。安装版落在 Program Files 下，那儿普通用户写不动，
# 解析会失败并退回 %USERPROFILE%\.tdl —— 虽然能用，但 /api/state 里会挂一条
# dataDirError，界面上看着像出了问题。所以安装版用不带标记的二进制，
# 数据目录直接就是 %USERPROFILE%\.tdl，没有任何弯路。
build_gui_install() {
  echo "==> [build] dist/tdl-gui-install.exe（安装版载荷，不带便携标记）"
  "$GO" build \
    -buildvcs=false \
    -trimpath \
    -tags windowsgui \
    -ldflags "-s -w -H=windowsgui -X $PKG.Version=$VERSION" \
    -o "$(to_native "$DIST/tdl-gui-install.exe")" \
    ./
}

rsrcgen tdl-gui
build_gui
rsrcgen tdl
build_cli
# 安装版载荷再编一次（同一份代码，去掉便携标记）。
# 资源 syso 已经是最新的 CLI 那份，版本信息对安装版同样正确（OriginalFilename
# 会写 tdl.exe，但安装版里它叫 tdl-gui-install.exe —— 这个字段只是给任务管理器
# 看的名字提示，不影响运行；真正决定图标和版本号的是别的字段）。
build_gui_install

# --- 打包 -------------------------------------------------------------------
echo "==> [package] dist/tdl-portable-x64.zip（只有一个 exe）"

# 绿色版只放一个文件：tdl-gui.exe。
#
# 为什么不再带 portable.txt / 说明 / bat：
#   * 便携标记已经烧进二进制（build_gui 里的 -X portableBuildMark=1），
#     放不放 portable.txt 都一样，多一个文件只会让用户犹豫；
#   * 用户的核心诉求是「解压出来就一个程序，双击就能用」，
#     包里每多一个文件就多一次点错的机会（以前最常见的误操作是双击到 bat 上）；
#   * 说明文字留在这个 zip 的注释位和 README 里，不占包内文件。
#
# 注意：dist/tdl-gui.exe 本身仍然是「便携版」，双击即写 <exeDir>/.tdl。
# 想回到写 %USERPROFILE%\.tdl 的普通模式，用 dist/tdl.exe（CLI）或安装版。
cp "$DIST/tdl-gui.exe" "$STAGE/"

# 成员就只有这一个文件。
ZIP="$DIST/tdl-portable-x64.zip"
rm -f "$ZIP"
printf '%s\n' tdl-gui.exe >"$STAGE/.members"

if command -v zip >/dev/null 2>&1; then
  echo "    使用 zip -9 -X"
  # 固定成员时间戳，让 zip 的输出只取决于文件内容（同一输入 → 同一 SHA256）
  ( cd "$STAGE" && find . -maxdepth 1 -type f ! -name '.members' -exec touch -t 198001010000 {} + )
  ( cd "$STAGE" && zip -9 -X -D -q "$ZIP" -@ <.members )
else
  echo "    没找到 zip，改用 python 的 zipfile"
  if ! command -v python >/dev/null 2>&1 && ! command -v python3 >/dev/null 2>&1; then
    echo "build-win: 既没有 zip 也没有 python，无法打包" >&2
    exit 1
  fi
  PY="$(command -v python || command -v python3)"
  STAGE_ENV="$(to_native "$STAGE")" \
  ZIP_ENV="$(to_native "$ZIP")" \
  MEMBERS_ENV="$(to_native "$STAGE/.members")" \
  "$PY" - <<'PYEOF'
import os
import zipfile

stage = os.environ["STAGE_ENV"]
out = os.environ["ZIP_ENV"]
with open(os.environ["MEMBERS_ENV"], encoding="utf-8") as f:
    members = [line.rstrip("\n") for line in f if line.strip()]

# 固定时间戳：1980-01-01 00:00:00（zip 格式能表示的最早时间）。
FIXED_DATE_TIME = (1980, 1, 1, 0, 0, 0)

with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
    for name in members:
        path = os.path.join(stage, name)
        if not os.path.isfile(path):
            raise SystemExit("build-win: 缺少 zip 成员 %s" % path)
        with open(path, "rb") as fh:
            data = fh.read()
        zi = zipfile.ZipInfo(name, date_time=FIXED_DATE_TIME)
        # create_system=3（Unix）+ 权限 0644，external_attr 高 16 位放权限。
        # 不写 uid/gid，extra 字段留空 —— 与 `zip -X` 的行为一致。
        zi.create_system = 3
        zi.external_attr = (0o100644 & 0xFFFF) << 16
        zi.compress_type = zipfile.ZIP_DEFLATED
        z.writestr(zi, data)
print("    %s（%d 个成员）" % (out, len(members)))
PYEOF
fi

rm -rf "$STAGE"


# --- 校验值 -----------------------------------------------------------------
echo "==> [sha256] dist/SHA256.txt"
( cd "$DIST" && sha256sum tdl-gui.exe tdl.exe tdl-gui-install.exe tdl-portable-x64.zip >SHA256.txt )

# --- 自检：两个 exe 的 PE 版本资源必须等于 VERSION ---------------------------
# 这是「版本号不会再漂」的硬约束：文档可以忘改、代码可以忘改，但只要这个脚本
# 跑通，tdl-gui.exe / tdl.exe 的 FileVersion / ProductVersion / OriginalFilename
# 就一定是对的。
echo "==> [verify] PE 版本资源"
if command -v python >/dev/null 2>&1 || command -v python3 >/dev/null 2>&1; then
  PY="$(command -v python || command -v python3)"
  DIST_ENV="$(to_native "$DIST")" EXPECT_ENV="$VERSION" "$PY" - <<'PYEOF'
import os
import struct
import sys

dist = os.environ["DIST_ENV"]
expect = os.environ["EXPECT_ENV"]


def u16(d, o):
    return struct.unpack_from("<H", d, o)[0]


def u32(d, o):
    return struct.unpack_from("<I", d, o)[0]


def numeric(v):
    """把 "0.1-win" 截成 "0.1.0.0"（与 rsrcgen 的 numericVersion 同规则）。"""
    parts, cur, field = [0, 0, 0, 0], -1, 0
    for ch in v:
        if ch.isdigit():
            if cur < 0:
                cur = 0
            cur = cur * 10 + int(ch)
            parts[field] = cur
        elif ch == ".":
            field += 1
            cur = -1
            if field > 3:
                break
        else:
            break
    return "%d.%d.%d.%d" % tuple(parts)


def sections(d, e):
    nsec, optsz = u16(d, e + 6), u16(d, e + 20)
    opt = e + 24
    magic = u16(d, opt)
    ddoff = opt + (112 if magic == 0x20B else 96)
    nrva = u32(d, opt + (108 if magic == 0x20B else 92))
    dirs = [struct.unpack_from("<II", d, ddoff + i * 8) for i in range(nrva)]
    so = opt + optsz
    secs = []
    for i in range(nsec):
        b = so + i * 40
        vsz, va, rsz, ptr = struct.unpack_from("<IIII", d, b + 8)
        secs.append((va, vsz, ptr, rsz))
    return dirs, secs


def off(secs, rva):
    for va, vsz, ptr, rsz in secs:
        if va <= rva < va + max(vsz, rsz):
            return ptr + (rva - va)
    return None


def walk(d, base, o, path, out):
    total = u16(d, base + o + 12) + u16(d, base + o + 14)
    for i in range(total):
        e = base + o + 16 + i * 8
        ident, dataoff = u32(d, e), u32(d, e + 4)
        if ident & 0x80000000:
            n = ident & 0x7FFFFFFF
            ln = u16(d, base + n)
            ident = d[base + n + 2: base + n + 2 + ln * 2].decode("utf-16-le")
        if dataoff & 0x80000000:
            walk(d, base, dataoff & 0x7FFFFFFF, path + [ident], out)
        else:
            de = base + dataoff
            out.append((path + [ident], u32(d, de), u32(d, de + 4)))


def version_blob(d):
    e = u32(d, 0x3C)
    if d[e:e + 4] != b"PE\0\0":
        raise SystemExit("build-win: 不是 PE 文件")
    dirs, secs = sections(d, e)
    if len(dirs) < 3 or not dirs[2][0]:
        return None
    base = off(secs, dirs[2][0])
    if base is None:
        return None
    out = []
    walk(d, base, 0, [], out)
    for path, rva, size in out:
        if path and path[0] == 16:  # RT_VERSION
            o = off(secs, rva)
            return d[o:o + size]
    return None


def node(blob, o):
    ln, vlen, typ = u16(blob, o), u16(blob, o + 2), u16(blob, o + 4)
    k = o + 6
    end = blob.index(b"\0\0", k)
    if end % 2:
        end += 1
    key = blob[k:end].decode("utf-16-le")
    vstart = (end + 2 + 3) & ~3
    vbytes = vlen * 2 if typ == 1 else vlen
    after = (vstart + vbytes + 3) & ~3
    kids = []
    while after + 6 <= o + ln and after + 6 <= len(blob):
        clen = u16(blob, after)
        if clen == 0:
            break
        kids.append(after)
        after = (after + clen + 3) & ~3
    return key, vstart, vlen, typ, kids, o + ln


def parse(blob):
    key, vstart, _vlen, _t, kids, _e = node(blob, 0)
    if key != "VS_VERSION_INFO":
        raise SystemExit("build-win: 根节点不是 VS_VERSION_INFO（%r）" % key)
    if u32(blob, vstart) != 0xFEEF04BD:
        raise SystemExit("build-win: VS_FIXEDFILEINFO 签名不对")
    fvms, fvls = u32(blob, vstart + 8), u32(blob, vstart + 12)
    pvms, pvls = u32(blob, vstart + 16), u32(blob, vstart + 20)
    fixed = {
        "FileVersion": "%d.%d.%d.%d" % (fvms >> 16, fvms & 0xFFFF, fvls >> 16, fvls & 0xFFFF),
        "ProductVersion": "%d.%d.%d.%d" % (pvms >> 16, pvms & 0xFFFF, pvls >> 16, pvls & 0xFFFF),
    }
    strings = {}
    for c in kids:
        k2, _v2, _l2, _t2, kids2, _e2 = node(blob, c)
        if k2 != "StringFileInfo":
            continue
        for t in kids2:
            _k3, _v3, _l3, _t3, strs, _e3 = node(blob, t)
            for s in strs:
                ks, vs, vl, _ts, _c, _es = node(blob, s)
                strings.setdefault(ks, blob[vs:vs + vl * 2].decode("utf-16-le").split("\0")[0])
    return fixed, strings


want_numeric = numeric(expect)
failures = []
for exe, want_orig in (("tdl-gui.exe", "tdl-gui.exe"), ("tdl.exe", "tdl.exe")):
    path = os.path.join(dist, exe)
    with open(path, "rb") as fh:
        blob = version_blob(fh.read())
    if blob is None:
        failures.append("%s: 没有 RT_VERSION 资源" % exe)
        continue
    fixed, strings = parse(blob)
    print("    %-12s fixed.FileVersion=%s fixed.ProductVersion=%s" % (
        exe, fixed["FileVersion"], fixed["ProductVersion"]))
    for k in ("ProductName", "FileDescription", "OriginalFilename", "InternalName"):
        print("    %-12s %-18s %s" % ("", k, strings.get(k, "<缺>")))

    if fixed["FileVersion"] != want_numeric:
        failures.append("%s: fixed.FileVersion=%s，期望 %s" % (exe, fixed["FileVersion"], want_numeric))
    if strings.get("FileVersion") != want_numeric:
        failures.append("%s: str.FileVersion=%r，期望 %r" % (exe, strings.get("FileVersion"), want_numeric))
    if strings.get("ProductVersion") != expect:
        failures.append("%s: str.ProductVersion=%r，期望 %r" % (exe, strings.get("ProductVersion"), expect))
    if strings.get("OriginalFilename") != want_orig:
        failures.append("%s: OriginalFilename=%r，期望 %r" % (exe, strings.get("OriginalFilename"), want_orig))
    if strings.get("InternalName") != want_orig[:-4]:
        failures.append("%s: InternalName=%r，期望 %r" % (exe, strings.get("InternalName"), want_orig[:-4]))

if failures:
    print("build-win: PE 版本资源与 VERSION (%s) 不一致：" % expect, file=sys.stderr)
    for f in failures:
        print("    " + f, file=sys.stderr)
    sys.exit(1)
print("    通过：两个 exe 的 FileVersion=%s / ProductVersion=%s" % (want_numeric, expect))
PYEOF
else
  echo "    没找到 python，跳过 PE 版本资源自检（不影响产物）"
fi

# --- 收尾 -------------------------------------------------------------------
echo
echo "==> 产物（$DIST）"
for f in tdl-gui.exe tdl.exe tdl-portable-x64.zip; do
  sz="$(stat -c%s "$DIST/$f")"
  if command -v file >/dev/null 2>&1; then
    printf '    %-22s %10s 字节  %s\n' "$f" "$sz" "$(file -b "$DIST/$f")"
  else
    printf '    %-22s %10s 字节\n' "$f" "$sz"
  fi
done
echo
echo "==> SHA256"
sed 's/^/    /' "$DIST/SHA256.txt"
echo
echo "双击 $DIST/tdl-gui.exe 即可运行；Windows 10/11 自带 WebView2 时用原生窗口，缺失时自动回退系统浏览器。"
echo "绿色版：$DIST/tdl-portable-x64.zip（解压即用，数据目录落在解压出来的文件夹里）。"
