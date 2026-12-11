#!/usr/bin/env bash
# Copyright (C) 2026 RuSheng920 — tdl-gui (AGPL-3.0-or-later), fork of github.com/iyear/tdl
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# 构建 Windows 发行版：一份安装包（setup）+ 一份绿色版（portable zip）。
#
#   bash scripts/build-setup.sh
#   MAKENSIS=/path/to/makensis bash scripts/build-setup.sh
#   SKIP_PORTABLE=1 bash scripts/build-setup.sh     # 已经有 dist/ 产物时跳过 build-win.sh
#
# 产物（dist/）：
#   tdl-setup-x64.exe      NSIS 安装包：可选安装路径、开始菜单/桌面快捷方式、控制面板卸载项
#   tdl-portable-x64.zip   绿色版：解压即用，不写注册表（由 build-win.sh 产出）
#   tdl-gui.exe / tdl.exe  两个可执行文件
#   SHA256.txt             四者校验值
#
# 版本号来自仓库根的 VERSION（build-win.sh 也只读它），不在脚本里写死。
#
# 依赖：
#   * 系统的 makensis（本脚本不自带 NSIS，仓库里也没有 tools/nsis）；
#   * build-win.sh 那一半只需要 Go + python（或 zip），没有 makensis 也能跑。
#
# 这个脚本会先把 build-win.sh 那一半跑完（exe + 绿色版 zip + 说明文件），
# 然后再找 makensis。找不到就明确报错并以非零退出，不会留下半成品安装包——
# dist/ 里只会有 build-win.sh 已经完整产出的那四样。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

DIST="${DIST:-$ROOT/dist}"

# 版本号只从 VERSION 文件读，和 build-win.sh 完全一致
VERSION_FILE="$ROOT/VERSION"
if [ ! -f "$VERSION_FILE" ]; then
  echo "build-setup: 找不到 $VERSION_FILE（版本号的唯一来源）" >&2
  exit 1
fi
VERSION="$(sed -n '1{s/\r$//;s/^[[:space:]]*//;s/[[:space:]]*$//;p;}' "$VERSION_FILE")"
if [ -z "$VERSION" ]; then
  echo "build-setup: $VERSION_FILE 是空的" >&2
  exit 1
fi

# 1) 先出 exe + 绿色版（这一步不需要 makensis）
if [ -n "${SKIP_PORTABLE:-}" ]; then
  echo "build-setup: SKIP_PORTABLE 已设置，跳过 build-win.sh"
  for f in tdl-gui.exe tdl.exe tdl-portable-x64.zip; do
    [ -f "$DIST/$f" ] || { echo "build-setup: $DIST/$f 不存在，不能跳过 build-win.sh" >&2; exit 1; }
  done
else
  echo "==> [1/3] build-win.sh（exe + 绿色版 + 说明 + SHA256）"
  DIST="$DIST" bash "$ROOT/scripts/build-win.sh"
fi

# 2) makensis —— 找不到就现在报错，不要先干一堆活再失败
MAKENSIS="${MAKENSIS:-}"
if [ -z "$MAKENSIS" ]; then
  if command -v makensis >/dev/null 2>&1; then
    MAKENSIS="$(command -v makensis)"
  else
    cat >&2 <<'MSG'
build-setup: 找不到 makensis，无法生成安装包 tdl-setup-x64.exe。

  build-win.sh 那一半已经跑完，dist/ 里的绿色版（tdl-portable-x64.zip）
  和两个 exe 是完整可用的，只有 NSIS 安装包没出。

  装一个 makensis 再重跑本脚本：
    Debian / Ubuntu : sudo apt-get install nsis
    Fedora          : sudo dnf install nsis
    macOS           : brew install makensis
    Windows         : 装 NSIS 3.x（https://nsis.sourceforge.io/），
                      然后用 MAKENSIS=C:\Program Files (x86)\NSIS\makensis.exe
    或者            : MAKENSIS=/path/to/makensis bash scripts/build-setup.sh

  只想拿绿色版的话不需要这个脚本：直接跑 scripts/build-win.sh 就够了。
MSG
    exit 2
  fi
fi
if [ ! -x "$MAKENSIS" ] && [ ! -f "$MAKENSIS" ]; then
  echo "build-setup: MAKENSIS=$MAKENSIS 不存在" >&2
  exit 2
fi

# NSIS 的 VIProductVersion 只认四段数字：0.1-win → 0.1.0.0（后缀 -win 之类丢掉）
FILE_VERSION="$(printf '%s' "$VERSION" | sed 's/[^0-9.].*$//')"
case "$FILE_VERSION" in
  *.*.*.*) : ;;
  *.*.*) FILE_VERSION="$FILE_VERSION.0" ;;
  *.*) FILE_VERSION="$FILE_VERSION.0.0" ;;
  *) FILE_VERSION="$FILE_VERSION.0.0.0" ;;
esac

# 3) 安装包的文件从绿色版里取：说明里的字节数/校验值已经在 build-win.sh 里填好了。
#    注意所有文件名必须是 ASCII：payload 目录里只要出现中文文件名，Debian 版 makensis
#    3.08 就会段错误（安装包里再用 /oname 改回中文名）。
PAYLOAD="$(mktemp -d)"
WORK="$(mktemp -d)"
# 无论从哪条路退出都要清掉临时目录（mktemp -d 在 /tmp 下，不写 $HOME）
trap 'rm -rf "$PAYLOAD" "$WORK"' EXIT

# portable.txt 不进 payload：安装版要用 %USERPROFILE%\.tdl
# （见 packaging/win/installer.nsi 文件头的说明）
#
# 安装版的 GUI 载荷用 dist/tdl-gui-install.exe（不带便携标记）：
# 装了便携标记的那个会试图写 <exeDir>/.tdl，而 Program Files 下普通用户
# 写不动，最后虽然会退回 %USERPROFILE%\.tdl，但界面上会挂一条 dataDirError。
cp "$DIST/tdl-gui-install.exe" "$PAYLOAD/tdl-gui.exe"
cp "$DIST/tdl.exe" "$PAYLOAD/"

# 取 zip 里的说明文件。没有 unzip 就用 python 的 zipfile（和 build-win.sh 打包时同一个库）。
#
# 注意：绿色版 zip 现在**只有** tdl-gui.exe 一个成员，取不到说明文件。
# 说明文字改从 packaging/win/ 直接拿源文件，不再依赖 zip 成员。
# 使用说明直接从源文件取（zip 里已经没有它了）。
cp "$ROOT/packaging/win/使用说明.txt" "$PAYLOAD/readme-cn.txt"

# AGPL-3.0：安装包里必须带协议全文和归属说明（装完的机器上要能读到）。
# 文件名用 ASCII，安装时再用 /oname 改回能看的中文/大写名。
cp "$ROOT/LICENSE" "$PAYLOAD/license.txt"
cp "$ROOT/NOTICE" "$PAYLOAD/notice.txt"

# 说明里的体积/校验值占位符按本次产物填。
install_size="$(stat -c%s "$PAYLOAD/tdl-gui.exe")"
install_sha="$(sha256sum "$PAYLOAD/tdl-gui.exe" | cut -d' ' -f1)"
sed -i "s|__TDG_SIZE__|${install_size}|g; s|__TDG_SHA256__|${install_sha}|g" "$PAYLOAD/readme-cn.txt"
if grep -q '__TDG_SIZE__\|__TDG_SHA256__' "$PAYLOAD/readme-cn.txt"; then
  echo "build-setup: 使用说明.txt 里的占位符没被替换干净" >&2
  exit 1
fi

# 安装后在「应用」里显示的体积（KB）。
_gui_sz=$(stat -c%s "$PAYLOAD/tdl-gui.exe")
_cli_sz=$(stat -c%s "$PAYLOAD/tdl.exe")
_doc_sz=$(stat -c%s "$PAYLOAD/readme-cn.txt")
_lic_sz=$(stat -c%s "$PAYLOAD/license.txt")
_not_sz=$(stat -c%s "$PAYLOAD/notice.txt")
ESTIMATED_KB=$(awk -v a="$_gui_sz" -v b="$_cli_sz" -v c="$_doc_sz" -v d="$_lic_sz" -v e="$_not_sz" \
  'BEGIN{printf "%d", (a+b+c+d+e)/1024}')

# makensis 3.08（Debian 构建）遇到长路径会段错误：
# 脚本路径超过 ~80 字符时必崩（在「Processing default plugins」那一步），
# 所以把脚本和输出都放到短路径的临时目录里编，完了再搬回 dist/。
#
# 同时在这里补 UTF-8 BOM：脚本里有大量中文，makensis 靠 BOM 判断编码，
# 没有就直接报 "Bad text encoding ... on line 1"。源码文件本身不存 BOM
# （编辑器/差异工具容易被它搞出假变更），每次复制时加上即可。
{
  printf '\xEF\xBB\xBF'
  cat "$ROOT/packaging/win/installer.nsi"
} >"$WORK/install.nsi"

NSIS_VERSION="$("$MAKENSIS" -VERSION 2>/dev/null | tail -1 || true)"
echo "==> [2/3] makensis ${NSIS_VERSION:-<版本未知>} → dist/tdl-setup-x64.exe"
echo "    APP_VERSION=$VERSION  FILE_VERSION=$FILE_VERSION  ESTIMATED_KB=$ESTIMATED_KB"

# 输出先写进临时目录，成功了才搬进 dist/：makensis 中途崩掉时 dist/ 里不会留下半成品
OUTFILE="$WORK/tdl-setup-x64.exe"
# 路径工具：makensis.exe 是原生 Windows 程序，不认 MSYS 风格 /f/... 路径。
to_native() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$1" 2>/dev/null || printf '%s' "$1"
  else
    printf '%s' "$1"
  fi
}
if ! NSISDIR="$(to_native "${NSISDIR:-F:/tdl-kf/work/tools/nsis-3.11}")" "$MAKENSIS" \
  -DAPP_VERSION="$VERSION" \
  -DFILE_VERSION="$FILE_VERSION" \
  -DESTIMATED_KB="$ESTIMATED_KB" \
  -DPAYLOAD="$(to_native "$PAYLOAD")" \
  -DOUTFILE="$OUTFILE" \
  -DICON="$(to_native "$ROOT/assets/win/icon.ico")" \
  "$WORK/install.nsi" >"$WORK/makensis.log" 2>&1; then
  cat "$WORK/makensis.log" >&2
  echo "build-setup: makensis 失败（没有产生安装包，dist/ 未被改动）" >&2
  exit 1
fi
grep -E "Total size|Output:" "$WORK/makensis.log" | sed 's/^/    /' || true

if [ ! -s "$OUTFILE" ]; then
  echo "build-setup: makensis 返回成功但没产出 $OUTFILE" >&2
  exit 1
fi
mv -f "$OUTFILE" "$DIST/tdl-setup-x64.exe"

# 4) 校验值（覆盖四个产物）
echo "==> [3/3] dist/SHA256.txt"
( cd "$DIST" && sha256sum tdl-gui.exe tdl.exe tdl-portable-x64.zip tdl-setup-x64.exe >SHA256.txt )

echo
echo "==> 发行产物（$DIST）"
for f in tdl-setup-x64.exe tdl-portable-x64.zip tdl-gui.exe tdl.exe; do
  sz="$(stat -c%s "$DIST/$f")"
  if command -v file >/dev/null 2>&1; then
    printf '    %-24s %10s 字节  %s\n' "$f" "$sz" "$(file -b "$DIST/$f")"
  else
    printf '    %-24s %10s 字节\n' "$f" "$sz"
  fi
done
echo
echo "==> SHA256"
sed 's/^/    /' "$DIST/SHA256.txt"
echo "==> done"
