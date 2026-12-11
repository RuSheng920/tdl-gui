# tdl-gui

<img align="right" src="docs/assets/img/logo.png" height="280" alt="">

> 📥 Telegram 下载器 —— 带 Windows 桌面图形界面

<a href="README.md">English</a> | 简体中文

<p>
<img src="https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-0078D4?style=flat-square" alt="">
<img src="https://img.shields.io/badge/Go-1.25-00ADD8?style=flat-square&logo=go" alt="">
<img src="https://img.shields.io/github/license/RuSheng920/tdl-gui?style=flat-square" alt="">
<img src="https://img.shields.io/github/v/release/RuSheng920/tdl-gui?color=red&style=flat-square" alt="">
</p>

本仓库是 [iyear/tdl](https://github.com/iyear/tdl) 的 fork，在原命令行工具之上加了一层
原生 Windows 桌面界面。命令行一行没删，上游所有子命令照旧可用。

![下载页](docs/img/winui-download.png)

## 图形界面带来了什么

tdl 原本只能敲命令。现在双击 `tdl-gui.exe` 就是一个真正的桌面软件：

- **左侧导航** —— 下载 / 聊天 / 上传 / 设置 / 诊断
- **扫码登录** —— 手机 Telegram 扫一下，不用开终端；也支持手机号 + 验证码 + 两步验证
- **实时任务列表** —— 每个任务的进度通过 SSE 推到界面，随时可以取消
- **会话浏览器** —— 浏览对话列表、把消息导出成 JSON、直接勾选群里的文件建下载任务
- **内置诊断** —— DNS、五个 Telegram DC 的连通性、系统时间偏差
- **深浅色主题、中英双语界面**

单个静态 exe，不用装 Go、Node、运行库或任何 DLL。系统里有 WebView2 就用原生窗口渲染，
没有就自动回退到系统浏览器 —— 在缺运行时的机器上不会崩溃。

<table>
<tr>
<td width="50%"><img src="docs/img/winui-chats.png" alt="聊天页"></td>
<td width="50%"><img src="docs/img/winui-upload.png" alt="上传页"></td>
</tr>
<tr>
<td><img src="docs/img/winui-settings.png" alt="设置页"></td>
<td><img src="docs/img/winui-doctor.png" alt="诊断页"></td>
</tr>
</table>

## 下载

到 [Releases](https://github.com/RuSheng920/tdl-gui/releases) 取构建好的包：

| 文件 | 说明 |
| --- | --- |
| `tdl-setup-x64.exe` | **安装版**。向导式安装，可选路径，建开始菜单/桌面快捷方式，写卸载项（「设置 → 应用」里能卸）。需要管理员权限。 |
| `tdl-portable-x64.zip` | **绿色版**。压缩包里只有一个 exe，解压到哪就在哪跑，删文件夹即卸载，一个注册表项都不写。 |
| `tdl.exe` | 原命令行版，上游全部子命令都在（`login` / `dl` / `up` / `chat` / `forward` / `migrate` / `doctor` …）。 |

两个包里的图形版和命令行版是**同一份源码编出来的同一个二进制**，区别只在「怎么摆到机器上」。

要求 Windows 10/11 x64。

### 校验产物

每次构建都会一起产出 `SHA256.txt`，比对方式：

```bat
certutil -hashfile tdl-gui.exe SHA256
```

不要在文档里抄具体大小和哈希 —— 它们每次构建都会变，抄进来就必然过期。

## 自己构建

```bash
bash scripts/build-win.sh
# -> dist/tdl-gui.exe  图形版（Windows 子系统，双击不弹黑框）
# -> dist/tdl.exe      命令行版（控制台子系统）
```

脚本会交叉编译两个二进制、把 `VERSION` 烧进 PE 版本资源，并在
`FileVersion` / `ProductVersion` 对不上时直接让构建失败。
打安装包还需要 PATH 里有 [`makensis`](https://nsis.sourceforge.io/)。

## 文档

- [Windows 图形界面说明](docs/windows-gui.md) —— 用法、退出与托盘行为、数据目录、窗口/浏览器回退、架构，以及验证到哪一步
- [上游 tdl 文档](https://docs.iyear.me/tdl/zh/) —— 命令行本身的全部内容

## 特性（继承自上游）

- 单文件启动
- 低资源占用
- 吃满你的带宽
- 比官方客户端更快
- 支持从受保护的会话中下载文件
- 具有自动回退和消息路由的转发功能
- 支持上传文件至 Telegram
- 导出历史消息/成员/订阅者数据至 JSON 文件

## 预览

预览中的速度已经达到了代理的限制，同时**速度取决于你是否是付费用户**。

![](docs/assets/img/preview.gif)

## 致谢与作者

**上游** —— [iyear/tdl](https://github.com/iyear/tdl)，作者 [iyear](https://github.com/iyear)
与[贡献者](https://github.com/iyear/tdl/graphs/contributors)。原代码库的著作权归他们所有。
本 fork 基于上游提交 `70c561c`。

**本 fork** —— Copyright (C) 2026 RuSheng920。下面这些是本仓库新写的，不是从上游
继承来的：

- 整个 Windows 桌面图形界面（`gui/`、`gui/web/`、`main_gui.go`、`cmd/gui.go`）——HTTP/SSE
  接口、任务调度、聊天浏览、媒体管线、内嵌网页前端及其多语言
- `cmd/doctor.go` 与 `core/util/netcheck`（DC 可达性、DNS、时钟偏移诊断）
- `core/downloader/chunk.go`（分块进度核算）以及建立在其上的下载器改动
- `pkg/prompt` 与 `app/login/preflight.go`（非交互式输入管道、登录前检查）
- Windows 打包链：`assets/win/rsrcgen`（从 `VERSION` 生成 PE 资源）、
  `packaging/win/installer.nsi`、`scripts/build-win.sh`、`scripts/build-setup.sh`
- `NOTICE` 第 2 节列出的全部 `*_test.go`

每个文件开头的版权头会说明属于哪一类：本仓库新建的文件带
`SPDX-License-Identifier: AGPL-3.0-or-later` 和 fork 版权行；改自上游的文件额外保留上游
版权行和「已修改」声明。

完整的逐文件清单见 [NOTICE](NOTICE)。

## 协议

AGPL-3.0-or-later —— 见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。

因为是 AGPL-3.0，任何把修改版当网络服务跑的人都要提供源码。图形界面里给出本仓库地址，
就是为了满足这一条。
