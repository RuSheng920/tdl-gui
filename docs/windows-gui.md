# tdl Windows 图形界面版

把 `tdl` 从一个命令行工具变成可以双击运行的 Windows 桌面软件：左侧导航（下载 / 聊天 / 上传 / 设置 / 诊断）、扫码登录、任务进度与日志实时刷新。

![下载页](img/winui-download.png)

## 下载与运行

| 文件 | 说明 |
| --- | --- |
| `dist/tdl-setup-x64.exe` | **安装版**：向导式安装，可选安装路径，建开始菜单/桌面快捷方式，写卸载项（「设置 → 应用」里能卸）。**需要系统里有 `makensis` 才会产出**，见「自己构建」 |
| `dist/tdl-portable-x64.zip` | **绿色版**：压缩包里只有一个 exe，解压即用，不写注册表、不建快捷方式，删文件夹即卸载（数据目录在解压出来的文件夹里） |
| `dist/tdl-gui.exe` | 图形界面版本体，双击即开，无控制台窗口，带程序图标与版本信息 |
| `dist/tdl.exe` | 命令行版，保留上游全部子命令（`login`/`dl`/`up`/`chat`/`forward`/`migrate`/`doctor`…） |

要求：Windows 10/11 x64。程序是单文件、静态链接，**不需要安装 Go、Node、运行时或任何 DLL**。

### 校验产物

**不要在文档里抄具体的大小和哈希**：它们每次构建都会变（Go 版本、依赖版本、源码任一处改动），
抄进来就必然过期——本文以前写的 `50,652,160 字节 / f08d7f20…d84f` 就是上一版的包。

权威来源是构建时一起产出的 `dist/SHA256.txt`：

```bat
certutil -hashfile tdl-gui.exe SHA256
```

得到的值应与 `dist/SHA256.txt` 里 `tdl-gui.exe` 那一行一致。
`build-win.sh` 在每次构建结束时还会自己校验两个 exe 的 PE 版本资源
（`FileVersion` / `ProductVersion` 必须等于 `VERSION`、`OriginalFilename` 必须是各自的文件名），
校验不过直接失败——所以「拿到的 exe 版本对不对」不靠查文档，靠构建时的断言。

另外可以确认的两个事实（与版本无关，构建脚本会打印）：

- 两个 exe 都是 `PE32+ executable x86-64`，`tdl-gui.exe` 是 GUI 子系统（`Subsystem = 2`，双击不弹黑框），
  `tdl.exe` 是控制台子系统（`Subsystem = 3`）；
- 导入表只有 `kernel32.dll`——没有任何 DLL 依赖，所以拷到干净机器上不会缺组件。

### 安装版和绿色版的区别

两个包里的 `tdl-gui.exe` / `tdl.exe` 是**同一份源码编出来的同一个二进制**，区别只在「怎么摆到机器上」：

- 安装版（`tdl-setup-x64.exe`，NSIS）：默认装到 `C:\Program Files\tdl`，目录页可以改任意路径；装完有开始菜单「tdl」文件夹（主程序 / 使用说明 / 卸载 tdl 三个快捷方式）、可选桌面图标；卸载信息写进注册表，装完在「设置 → 应用」里看得到、卸得掉。需要管理员权限（写 Program Files 和 HKLM）。
- 绿色版（`tdl-portable-x64.zip`）：**压缩包里只有一个 `tdl-gui.exe`**，解压到哪就在哪跑，一个注册表项都不写；升级就是把新 zip 覆盖解压，卸载就是删文件夹。
- 便携标记**烧进了二进制**（构建时 `-X ...portableBuildMark=1`），不是靠旁边的 `portable.txt`。所以绿色版只有一个文件，也没有「删掉某个文件就变回普通模式」这种机关；要普通模式就用安装版或 `dist/tdl-gui.exe`。
- 卸载（两种方式都是）**不会**动数据目录。绿色版的 WebView2 缓存就在解压出来的文件夹里（`<数据目录>\WebView2`），删文件夹即清干净；安装版的 WebView2 缓存在 `%LOCALAPPDATA%\tdl\WebView2`，想清干净要自己删。

### 数据目录

按下面的顺序取第一个可用的（`pkg/consts` 的 `resolveDataDir`）：

1. 环境变量 `TDL_DATA_DIR`；
2. **便携版构建**（`PortableBuild()`，编译期烧入的标记）→ `<exe 所在目录>\.tdl`；
3. exe 同目录下存在 `portable.txt` → `<exe 所在目录>\.tdl`（手动改便携的老办法，仍然有效）；
4. `%USERPROFILE%\.tdl`（默认）。

绿色版 zip 里只有一个 exe，便携性来自编译进二进制的标记，所以解压出来就是真正的便携版：
登录态、配置、日志，连 WebView2 的用户数据都留在解压出来的文件夹里。
想在普通版上手动便携，就在 exe 旁边放一个空的 `portable.txt`，效果一样。
`dist/` 里不会留 `portable.txt`——它只在你自己手动配置时才有。

数据目录里有什么：

| 文件 | 内容 |
| --- | --- |
| `gui.log` | 窗口外壳的日志（为什么退化成浏览器、端口占用等） |
| `gui.json` | 界面设置（下载目录、代理、线程数、语言、主题） |
| `gui.lock` | 单实例锁，运行中才存在，退出时自动清理 |
| `gui-window.json` | 上一次尝试开窗口的结果，**只用于写日志**，不再影响行为 |
| `gui-port.txt` | `--server` 模式下实际监听的端口 |
| `data\` | 登录态与 tdl 会话数据（bolt 数据库；**不是**一个叫 `tdl.session` 的文件） |
| `log` | 下载 / 网络日志 |
| `downloads\` | 下载目录的默认值是 `%USERPROFILE%\Downloads\tdl`，界面里可以改 |

任何一步解析失败都不会让程序 panic：按顺序往下试，全都不行退到 `%TEMP%\tdl-<pid>`，
原因写在 `DataDirError` 里，会出现在 `gui.log` 和 `/api/state` 的响应里。

### 窗口与浏览器模式

- 系统里有 WebView2（Win11 自带，Win10 大多随 Edge 更新安装）时，用原生窗口显示界面；
- 没有 WebView2、或 WebView2 装了但起不来（被策略禁用/运行时装坏），**不会崩溃也不会静默退出**：先查注册表与 `Microsoft\EdgeWebView\Application\*` 目录，确认不到就立刻改用默认浏览器；能确认到但初始化卡住，**最多等 30 秒**（`windowInitTimeout`，`gui/shell_windows.go`）就收掉窗口、改用浏览器；
- **每次启动都会重新尝试开窗口**。`gui-window.json` 里的历史失败只用来往日志里写一行「上次没成功，这次仍然重试」，不会让后续启动直接走浏览器。
- `--window` 因此**不再改变任何行为**：它只多写一行日志（`gui/shell_windows.go`）。想强制浏览器用 `--browser`。

## 用起来

1. 双击 `tdl-gui.exe`；
2. 右上角「扫码登录」→ 手机 Telegram「设置 → 设备 → 连接设备」扫码；也可以切到手机号 + 验证码 + 两步验证密码的流程；
3. 「下载」页粘贴 `https://t.me/...` 链接（支持一次多行，或把 `tdl` 导出的 `.json` 拖进窗口），选保存目录，点「开始下载」；
4. 「聊天」页可以浏览会话列表、导出某个会话的消息，导出的 JSON 能直接作为再次下载的输入；
   选中一个群聊/频道后点右侧「选择文件下载」，可以勾选（支持全选、清空、加载更早消息）它里面的文件，
   直接建下载任务，不用再手工拼链接；
5. 「诊断」页检查 DNS / 各 DC 连通性 / 系统时间——国内网络大概率需要先在「设置」里填代理。

![设置页](img/winui-settings.png)

任务区是真实的队列：同类任务串行（避免全局参数互相干扰）、不同类并行，可随时取消；进度通过 SSE 推送到界面，不需要轮询。

![聊天页](img/winui-chats.png)

![上传页](img/winui-upload.png)

![诊断页](img/winui-doctor.png)

### 怎么退出

- 窗口模式：点右上角 × 会弹一个三选一对话框——「是」最小化到托盘继续跑、「否」直接退出、「取消」什么都不做。
  托盘图标左键点一下就是把窗口叫回来，右键菜单有「显示主窗口 / 隐藏到托盘 / 退出 tdl」。
- 不想要托盘常驻：`tdl-gui.exe --no-tray`（或 `tdl-gui.exe gui --no-tray`），这时点 × 直接退出，不弹框、不留图标。
- 浏览器模式：关标签页**不会**退出进程，回环服务还在跑。要在右上角账号菜单里点「退出程序」
  （需要点两次确认），它发 `POST /api/quit`，进程优雅退出。
- 命令行 / 管道里：`Ctrl+C`。

## 为什么打开的是浏览器，而不是独立窗口

tdl-gui.exe 是「WebView2 外壳 + 本地 HTTP 服务」：正常情况下它建一个原生窗口（Win32 + WebView2 控件），
窗口里加载的就是同一套界面；只有在**这台机器开不出原生窗口**时，才退回系统默认浏览器。

判断依据全在数据目录的 `gui.log` 里（默认 `%USERPROFILE%\.tdl\gui.log`；便携版在 `<exe 所在目录>\.tdl\gui.log`），常见三种：

| 日志 / 提示条原因 | 含义 | 怎么修 |
| --- | --- | --- |
| `没有检测到 Microsoft Edge WebView2 Runtime` | 系统缺 WebView2 运行时（Win11 自带；Win10 一般随 Edge 装好，但被精简过的系统可能没有） | 装 [WebView2 Runtime](https://go.microsoft.com/fwlink/p/?LinkId=2124703)（微软官方，约 2 MB 引导安装），再重新打开 |
| `窗口初始化超时` / `窗口 30s 内没有就绪（WebView2 初始化卡住）` | 运行时在，但创建控件卡住（杀软拦截、代理/VPN 的 LSP 干扰、显卡驱动异常）。日志里还会有 `窗口在 30s 内没有就绪，主动关窗并改用浏览器` | 先把 WebView2 用户数据目录（默认 `%LOCALAPPDATA%\tdl\WebView2`）删掉重试；仍失败就临时关掉安全软件试一次 |
| `WebView2 初始化失败` / `创建窗口失败：…` / `窗口创建后初始化失败：…`（带上游错误码） | 运行时文件损坏或环境创建失败 | 在「设置 → 应用」里修一下 WebView2 Runtime，或重装 |

界面顶部会显示一条黄色提示条，写明本次为什么进了浏览器模式，带 × 可以关掉。
**「下载 WebView2 运行时」这个链接只在原因文本里含 `webview2`（不区分大小写）时才出现**
（`gui/web/app.js` 的 `renderBrowserBanner`）；原因是「窗口初始化超时」这类不含 `webview2` 的字符串时，
提示条上只有文字和关闭按钮，要装运行时得自己点上面那行链接。
浏览器模式下提示条还会多一句：关掉标签页不会退出程序，退出要用账号菜单里的「退出程序」。

想强制走浏览器：

```bat
tdl-gui.exe --browser          :: 一定要浏览器（不带子命令也行，会自动补 gui）
tdl-gui.exe gui --browser      :: 等价的完整写法
```

## 打不开怎么办

双击后如果**什么窗口都没出现**，按这个顺序查：

0. **先确认不是旧包**：右键 `tdl-gui.exe` → 属性 → 「详细信息」页看**文件版本**，
   它必须和同一次产出的 `dist/SHA256.txt` 是同一批（`build-win.sh` 会校验这一点）。
   对不上就是老版本（老版本没有兜底逻辑：上游 go-webview2 在 WebView2 环境/控制器创建失败时走 `log.Fatal`，而 `-H=windowsgui` 构建没有控制台，进程直接退出，任务管理器里连残留都看不到）；
1. **看日志**：数据目录的 `gui.log`（按 `TDL_GUI_LOG` → `TDL_DATA_DIR` → 便携版标记 / `portable.txt` → `%USERPROFILE%\.tdl` 的顺序确定位置）。第一行是启动参数和版本，后面写清楚是「WebView2 没装 → 改用浏览器」还是别的错误；
2. **没装 WebView2**：几百毫秒内自动改用默认浏览器，页面顶部有提示条；连浏览器也没起来时，日志里会给出完整 URL，复制到浏览器即可（URL 带一次性令牌，别外传）；
3. **SmartScreen / 杀毒**：exe 没有代码签名，第一次运行 Windows 可能提示「Windows 已保护你的电脑」→ 点「更多信息 → 仍要运行」；某些杀软会直接删掉单文件 Go 程序，需要加白名单；
4. **还是没反应**：用命令行版跑同一条路径，报错会直接打印在控制台里：

   ```bat
   tdl.exe gui
   ```

> 启动失败时程序会弹一个原生错误对话框（含日志路径），不会再「双击没反应」。

## 命令行仍然可用

```bat
:: 只开服务、不开窗口（把它挂在自己的壳/浏览器里，或者远程调试）
tdl-gui.exe --server --port 18080

:: 指定端口 0 = 随机端口，端口号会写进数据目录的 gui-port.txt
tdl-gui.exe --server --port 0

:: 强制走浏览器，不建 WebView2 窗口
tdl-gui.exe --browser

:: 不要托盘常驻：点 × 直接退出
tdl-gui.exe --no-tray

:: 上游 CLI 全部保留（参数里有已知子命令时不会被当成 gui 的参数）
tdl.exe login
tdl.exe dl -u https://t.me/xxx/123 --continue
tdl.exe version
tdl-gui.exe dl -u https://t.me/xxx/123    :: 图形版 exe 也能直接跑 CLI
```

同一个数据目录只会有一个实例（`gui.lock`，内含访问令牌，退出时自动清理）。第二个实例启动时：

- 已有实例是**窗口模式**：把那个窗口提到前台（`ShowWindow(SW_RESTORE)` + `SetForegroundWindow`），**不会再开一个浏览器标签页**；
  激活前会核对句柄是否还属于锁里记的那个进程，句柄已死或被别的进程复用了才退回开浏览器；
- 已有实例是**浏览器模式**（或锁是旧格式、没有 mode/hwnd）：打开那个实例的 URL。

## 自己构建

在任意平台（Linux 交叉编译也行，不需要 Windows 机器、mingw 或 WebView2 SDK）：

```bash
# 版本号来自仓库根的 VERSION（当前 0.22.0-win），不要用环境变量改
bash scripts/build-win.sh      # -> dist/tdl-gui.exe、tdl.exe、tdl-portable-x64.zip、SHA256.txt
bash scripts/build-setup.sh    # 先跑 build-win.sh，再加一个 dist/tdl-setup-x64.exe
```

`build-win.sh` 只用 Go 和 python（或 `zip`）——**不需要 `makensis`**。
`build-setup.sh` 额外需要**系统里装了 `makensis`**：仓库里没有自带的 NSIS（没有 `tools/nsis/`），
找不到时它会打印安装指引并以非零退出，**不会留下半成品安装包**，但 `build-win.sh` 那一半已经跑完了。

可选的环境变量：`GO_BIN=/path/to/go`（默认依次找 `../go/go/bin/go`、`../tools/go/bin/go`、`PATH`）、
`GOPATH` / `GOCACHE` / `GOTMPDIR`（默认 `../gopath`、`../gocache`、`../gotmp`，和这台机器上真实的模块缓存一致）、
`DIST=`（默认 `dist/`）。

Windows 上编安装包时还要告诉脚本 `makensis` 在哪（它在 `PATH` 里的话可以省掉）：

```bash
MAKENSIS="F:/tdl-kf/work/tools/nsis-3.11/makensis.exe" \
NSISDIR="F:/tdl-kf/work/tools/nsis-3.11" \
SKIP_PORTABLE=1 bash scripts/build-setup.sh
```

`NSISDIR` 是 NSIS 的安装根目录（里面有 `Stubs/`、`Plugins/`、`Include/`），`makensis.exe` 靠它找标准库；
不传时脚本默认取 `F:/tdl-kf/work/tools/nsis-3.11`。
`SKIP_PORTABLE=1` 表示「exe 和绿色版已经出好了，只重打安装包」——它会先检查那三个产物在不在，缺一个就报错退出。

两个脚本内部就是两条 `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build`：

- 图形版加 `-tags windowsgui -ldflags "-H=windowsgui"`，去掉控制台窗口；
- 两个版本都带 `-s -w -trimpath`，版本号用 `-X github.com/iyear/tdl/pkg/consts.Version=...` 注入，界面右下角与 `/api/health` 都能看到；
- 都带 **`-buildvcs=false`**：产物里不写 `vcs.revision` / `vcs.time` / `vcs.modified`，
  所以同一份源码在任何 git 状态下都能得到逐字节相同的 exe；
- 必须 `unset GOFLAGS GOWORK`：这是 Go workspace（`go.work` use 了 `.`、`core`、`extension`），
  `GOWORK=off` 会报 `no required module provides package github.com/iyear/tdl/core/util/netcheck`，
  `-mod=mod` 会报 `-mod may only be set to readonly or vendor when in workspace mode`。

图标、清单与版本信息由 `assets/win/rsrcgen` 在每次构建前生成到仓库根的 `rsrc_windows_amd64.syso`。
**两个 exe 的资源是不同的**：`go build` 会把包目录里所有匹配 `windows_amd64` 的 `*.syso` 一起 link 进去，
两个并存会冲突，所以脚本的顺序是「生成 GUI 资源 → 编 `tdl-gui.exe` → 用 `-name tdl` 重新生成 → 编 `tdl.exe`」，
最后磁盘上只留 CLI 那一个。差异只在这几个字段：

| 字段 | `tdl-gui.exe` | `tdl.exe` | 为什么 |
| --- | --- | --- | --- |
| `OriginalFilename` | `tdl-gui.exe` | `tdl.exe` | 详情页显示的文件名必须和实际文件名一致（以前两个都是 `tdl-gui.exe`） |
| `InternalName` | `tdl-gui` | `tdl` | 同上 |
| `ProductName` | `tdl GUI` | `tdl` | 命令行版不是 GUI |
| `Comments` | `… with a Windows GUI (WebView2)` | `… (command line)` | 同上 |
| `CompanyName` / `LegalCopyright` / `FileDescription` | 相同 | 相同 | 同一份源码、同一作者、同一许可证、同一个程序 |

`build-setup.sh` 里保留了 `makensis 3.08`（Debian 构建）的两个坑的绕行：
**脚本路径过长会段错误**（在 Processing default plugins 阶段），所以把 `.nsi` 和输出都放到短路径的临时目录里编，完了再搬回 `dist/`；
`FileFunc` 的 `${GetSize}` 宏和 `!if` 在这个版本上也会崩，所以安装体积改成构建时算好传 `-DESTIMATED_KB`。
另外载荷文件名必须是 ASCII（非 ASCII 文件名会让它段错误），安装时用 `/oname` 改回中文名。

### `.nsi` 里的中文与 ASCII 载荷名

`.nsi` 本身不受 `.bat` 那套限制：NSIS 按 UTF-8（带 BOM）读脚本，中文 `File /oname=使用说明.txt` 没问题。
但**载荷文件名必须是 ASCII**（`makensis 3.08` 遇到非 ASCII 文件名会段错误），所以 `dist/` 里叫 `readme-cn.txt`，安装时用 `/oname` 改回 `使用说明.txt`。

> 早期版本在 `packaging/win/` 下放过 `打开日志.bat` 和 `浏览器模式.bat`，靠 `.bat` 给用户双击。
> 现在都不再随包分发（zip 只有一个 exe，安装包只放主程序 / 命令行版 / 使用说明），这两个文件已经删掉。
> 找日志请直接看数据目录的 `gui.log`，强制浏览器用 `--browser`。

## 结构

```
tdl-gui.exe
├── Go 后端        127.0.0.1 回环 HTTP + SSE，只监听本机
│   ├── /api/*     登录、任务、配置、文件浏览、诊断（除健康检查外都要令牌）
│   └── 静态页     go:embed 打包的 SPA（无 CDN、无外网请求）
└── 窗口层         WebView2（纯 Go 绑定，无 CGO）→ 失败则回退系统浏览器
```

界面是单页应用（原生 HTML/CSS/JS，无框架、无构建步骤），深色/浅色主题、中英双语，全部资源内嵌进 exe，所以离线也能开。接口约定见 [gui/API.md](../gui/API.md)。

## 验证情况（诚实记录）

**在本机（Windows 上的 MSYS bash，Go 1.25.8）真正跑过的**：

- `bash scripts/build-win.sh` 一条命令产出四个产物：`tdl-gui.exe`、`tdl.exe`、`tdl-portable-x64.zip`、`SHA256.txt`；
- `sha256sum dist/*` 与 `dist/SHA256.txt` 逐行一致；
- `file -b` 与自写的 PE 解析确认：`tdl-gui.exe` 是 `Subsystem = 2`（GUI），`tdl.exe` 是 `Subsystem = 3`（控制台），
  两者都是 `PE32+ x86-64`、导入表只有 `kernel32.dll`；
- 解析两个 exe 的 `RT_VERSION` 资源：`FileVersion` / `ProductVersion` 等于 `VERSION`，
  `OriginalFilename` 分别是 `tdl-gui.exe` 和 `tdl.exe`（以前两个 exe 的资源都声称自己是 `tdl-gui.exe`）；
- `go build ./...` 与 `go vet ./gui/` 零错误；`gui` 包与 `pkg/consts` 的单测通过；
- zip 成员只有一个 `tdl-gui.exe`（不再带说明/bat/`portable.txt`，便携标记已烧进二进制）；
- `bash scripts/build-setup.sh` 在没有 `makensis` 的机器上按预期报错退出、不留半成品。

**还没验证的（需要一台真实的 Windows 桌面 + 一个 Telegram 账号）**：

- WebView2 原生窗口的实际外观、DPI 缩放、任务栏图标（本机验证环境没有 Windows 桌面会话，也没有装 WebView2 运行时）；
- 「第二个实例把已有窗口提到前台」这条路径（代码在 `gui/shell_windows.go` 的 `activateExisting`，只在真窗口下能跑）；
- Telegram 登录、下载、上传的端到端链路——本机到 Telegram 的 DC 全部超时，所以只验证到「请求正确发出并给出结构化错误」这一步。

**后来补上的验证**（用 `makensis 3.11` + 真实安装/卸载）：

- 便携版落盘：解压 `tdl-portable-x64.zip` 直接跑，数据目录落在 `<exe 所在目录>\.tdl`，`exeDir\.tdl = True`；
- 安装版落盘：静默装到自定义目录后运行，数据目录仍是 `%USERPROFILE%\.tdl`，**不写** `exeDir\.tdl`；
- 安装项：64 位卸载键存在、`WOW6432Node` 下没有同名键（`SetRegView 64` 生效），开始菜单 3 个 lnk + 桌面 `tdl.lnk` 都在；
- 从「伪造的旧版残留」升级安装：`WOW6432Node` 旧键与指向已删目录的死 lnk（`浏览器模式.lnk` / `打开日志.lnk`）被清掉；
- 卸载：四个注册表键 + 安装目录 + 桌面快捷方式全部清除；
- 关闭窗口三选一（是=最小化到托盘 / 否=退出 / 取消=什么都不做）、托盘左键叫回窗口、托盘菜单退出，四条路径实测通过；
- `--no-tray` 启动后点 × 直接退出、不弹框（`dialog=0`）。
