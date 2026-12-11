; Copyright (C) 2026 RuSheng920 — tdl-gui (AGPL-3.0-or-later), fork of github.com/iyear/tdl
; SPDX-License-Identifier: AGPL-3.0-or-later
; tdl Windows 安装包（NSIS 3.x，Unicode）
;
; 由 scripts/build-setup.sh 调用，宏从命令行传入：
;   /DAPP_VERSION=0.1-win   显示给用户的版本（来自仓库根的 VERSION）
;   /DFILE_VERSION=0.1.0.0    PE 资源里的四段版本号（APP_VERSION 去掉 -win 后补 0）
;   /DESTIMATED_KB=98936       「应用」里显示的占用（KB）
;   /DPAYLOAD=<目录>           载荷目录，文件名必须是 ASCII（见下）
;   /DOUTFILE=<路径>           输出的 setup.exe
;   /DICON=<ico>               安装包/卸载程序图标
;
; 载荷：tdl-gui.exe（GUI）、tdl.exe（CLI）、readme-cn.txt（说明）、
; license.txt（AGPL-3.0 全文）、notice.txt（归属与改动清单）。
; 后两个是协议要求：分发二进制必须同时给出许可证，装完的机器上要能读到。
; 安装版**不能**用便携标记那个 —— 装在 Program Files 下写不动，
; 而且「卸载后重装」不该把登录态一起带走。所以安装版调用时用 /DPORTABLE=0，
; 由 build-setup.sh 换成不带便携标记的二进制。
;
; 载荷目录里为什么全是 ASCII 名字：Debian 版 makensis 3.08 在某些情况下会对
; 非 ASCII 文件名段错误。
;
; 两种交付形态的分工：
;   绿色版（tdl-portable-x64.zip）= 只有 tdl-gui.exe 一个文件，解压双击即用；
;   安装版（tdl-setup-x64.exe）  = 选路径 + 桌面快捷方式 + 开始菜单 + 卸载项。

Unicode true

!include "MUI2.nsh"
!include "FileFunc.nsh"

!ifndef APP_VERSION
  !define APP_VERSION "0.0.0"
!endif
!ifndef FILE_VERSION
  !define FILE_VERSION "0.0.0.0"
!endif
!ifndef ESTIMATED_KB
  !define ESTIMATED_KB 0
!endif
!ifndef PAYLOAD
  !error "缺少 /DPAYLOAD"
!endif
!ifndef OUTFILE
  !error "缺少 /DOUTFILE"
!endif
!ifndef ICON
  !define ICON "..\..\assets\win\icon.ico"
!endif

!define PRODUCT_NAME "tdl Telegram 下载器"
!define PRODUCT_KEY "Software\tdl"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\tdl"
!define APP_EXE "tdl-gui.exe"

Name "${PRODUCT_NAME}"
BrandingText "tdl ${APP_VERSION}"
OutFile "${OUTFILE}"
InstallDir "$PROGRAMFILES64\tdl"
InstallDirRegKey HKLM "${PRODUCT_KEY}" "InstallDir"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
SetCompressorDictSize 32
ShowInstDetails show
ShowUninstDetails show

VIProductVersion "${FILE_VERSION}"
VIAddVersionKey "ProductName" "${PRODUCT_NAME}"
VIAddVersionKey "FileDescription" "tdl Windows 安装程序"
VIAddVersionKey "FileVersion" "${APP_VERSION}"
VIAddVersionKey "ProductVersion" "${APP_VERSION}"
VIAddVersionKey "CompanyName" "tdl-gui contributors"
; 本程序是 AGPL-3.0（不是 MIT）。这一行以前写错了，装出来的 exe 属性页
; 会声称自己是 MIT，和仓库里的 LICENSE 直接矛盾。
VIAddVersionKey "LegalCopyright" "AGPL-3.0-or-later · tdl-gui (fork of iyear/tdl)"

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_ABORTWARNING

; 欢迎页：一句话说清这是个装机器的程序，不是绿色版。
!define MUI_WELCOMEPAGE_TITLE "安装 ${PRODUCT_NAME} ${APP_VERSION}"
!define MUI_WELCOMEPAGE_TEXT "安装程序会把 tdl 装到你的电脑上，并创建桌面和开始菜单快捷方式。$\r$\n$\r$\n不想装、只想拿来就用？去下载绿色版压缩包：解压出来只有一个 tdl-gui.exe，双击即可，不写注册表。$\r$\n$\r$\n点「下一步」继续。"

!insertmacro MUI_PAGE_WELCOME
; 选安装路径（用户要求的「选择安装路径」就在这一步）
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES

!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "立即运行 tdl"
!define MUI_FINISHPAGE_SHOWREADME "$INSTDIR\使用说明.txt"
!define MUI_FINISHPAGE_SHOWREADME_TEXT "打开使用说明"
!define MUI_FINISHPAGE_SHOWREADME_NOTCHECKED
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"

Section "主程序（必需）" SEC_MAIN
  SectionIn RO
  SetShellVarContext all
  SetOutPath "$INSTDIR"

  ; makensis 编译出的安装程序是 32 位进程，默认写 HKLM 会被系统重定向到
  ; WOW6432Node。tdl 本身是 64 位程序，卸载项必须落在 64 位视图里，
  ; 否则「设置 → 应用」和多数卸载工具都看不到它。
  ; SetRegView 只能在 Section / Function 内部调用，所以放在这里而不是文件头。
  SetRegView 64

  ; 载荷用 ASCII 文件名，安装时改回原名。
  File "${PAYLOAD}\tdl-gui.exe"
  File "${PAYLOAD}\tdl.exe"
  File /oname=使用说明.txt "${PAYLOAD}\readme-cn.txt"
  ; AGPL-3.0 §4/§5：分发二进制必须同时给出许可证全文。
  ; 安装包以前不带 LICENSE，装完的机器上没有任何地方能看到协议原文。
  File /oname=LICENSE.txt "${PAYLOAD}\license.txt"
  File /oname=NOTICE.txt "${PAYLOAD}\notice.txt"

  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; 开始菜单：先清掉旧版本可能留下的多余项（0.21 版有「浏览器模式」
  ; 和「打开日志」两个 .lnk，新版本不再生成它们，升级时得删掉，
  ; 否则开始菜单里会挂着指向不存在文件的死链接）。
  Delete "$SMPROGRAMS\tdl\浏览器模式.lnk"
  Delete "$SMPROGRAMS\tdl\打开日志.lnk"

  CreateDirectory "$SMPROGRAMS\tdl"
  CreateShortcut "$SMPROGRAMS\tdl\tdl.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
  CreateShortcut "$SMPROGRAMS\tdl\使用说明.lnk" "$INSTDIR\使用说明.txt"
  CreateShortcut "$SMPROGRAMS\tdl\卸载 tdl.lnk" "$INSTDIR\uninstall.exe"

  WriteRegStr HKLM "${PRODUCT_KEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKLM "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKLM "${UNINST_KEY}" "Publisher" "tdl community build"
  WriteRegStr HKLM "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${UNINST_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNINST_KEY}" "NoRepair" 1
  WriteRegDWORD HKLM "${UNINST_KEY}" "EstimatedSize" ${ESTIMATED_KB}

  ; 早期安装包把卸载项写进了 WOW6432Node（当时没有 SetRegView 64）。
  ; 从旧版升级上来时那条键还在，会让「设置 → 应用」里出现两个 tdl，
  ; 且旧那条的卸载程序可能指向已删除的目录。这里顺手清掉。
  SetRegView 32
  DeleteRegKey HKLM "${UNINST_KEY}"
  DeleteRegKey HKLM "${PRODUCT_KEY}"
  SetRegView 64
SectionEnd

; 桌面快捷方式单独成节，但默认勾选 —— 用户要求的「创建桌面快捷方式」。
Section "桌面快捷方式" SEC_DESKTOP
  SetShellVarContext all
  CreateShortcut "$DESKTOP\tdl.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\${APP_EXE}" 0
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SEC_MAIN} "tdl 的主程序和命令行版，以及使用说明、开始菜单项和卸载程序。"
  !insertmacro MUI_DESCRIPTION_TEXT ${SEC_DESKTOP} "在桌面放一个 tdl 图标，不想要可以取消勾选。"
!insertmacro MUI_FUNCTION_DESCRIPTION_END

Section "Uninstall"
  SetShellVarContext all
  SetOutPath "$TEMP"
  ; 与安装段一致：默认在 64 位视图里删，末尾再回 32 位视图扫一遍旧键。
  SetRegView 64

  ; 只删安装时写进来的东西。下面两处是故意不删的：
  ;
  ; 1. %USERPROFILE%\.tdl —— 登录态、配置、日志、下载记录都在这里。
  ;    卸载不该替用户清登录态（重装还要用），使用说明.txt 里也写明了这一点。
  ;
  ; 2. %LOCALAPPDATA%\tdl\WebView2 —— WebView2 的用户数据目录（cookie/缓存/
  ;    本地存储）。它不属于安装目录，删掉不会让卸载更干净，只会让下次启动
  ;    重新初始化更慢。

  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\tdl.exe"
  Delete "$INSTDIR\使用说明.txt"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\NOTICE.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"

  Delete "$SMPROGRAMS\tdl\tdl.lnk"
  Delete "$SMPROGRAMS\tdl\使用说明.lnk"
  Delete "$SMPROGRAMS\tdl\卸载 tdl.lnk"
  ; 旧版本残留
  Delete "$SMPROGRAMS\tdl\浏览器模式.lnk"
  Delete "$SMPROGRAMS\tdl\打开日志.lnk"
  RMDir "$SMPROGRAMS\tdl"
  Delete "$DESKTOP\tdl.lnk"

  DeleteRegKey HKLM "${UNINST_KEY}"
  DeleteRegKey HKLM "${PRODUCT_KEY}"
  ; 旧版本可能写在 WOW6432Node 下（SetRegView 64 之前的行为）
  SetRegView 32
  DeleteRegKey HKLM "${UNINST_KEY}"
  DeleteRegKey HKLM "${PRODUCT_KEY}"
  SetRegView 64
SectionEnd
