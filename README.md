# tdl-gui

<img align="right" src="docs/assets/img/logo.png" height="280" alt="">

> 📥 Telegram Downloader — with a Windows desktop GUI

English | <a href="README_zh.md">简体中文</a>

<p>
<img src="https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-0078D4?style=flat-square" alt="">
<img src="https://img.shields.io/badge/Go-1.25-00ADD8?style=flat-square&logo=go" alt="">
<img src="https://img.shields.io/github/license/RuSheng920/tdl-gui?style=flat-square" alt="">
<img src="https://img.shields.io/github/v/release/RuSheng920/tdl-gui?color=red&style=flat-square" alt="">
</p>

This is a fork of [iyear/tdl](https://github.com/iyear/tdl) that adds a native Windows
desktop interface on top of the original command-line tool. The CLI is untouched — every
upstream subcommand still works.

![Download page](docs/img/winui-download.png)

## What the GUI adds

tdl used to be command-line only. Double-click `tdl-gui.exe` and you get a real desktop app:

- **Sidebar navigation** — Download / Chats / Upload / Settings / Doctor
- **QR-code login** — scan with your phone, no terminal needed; phone + code + 2FA also available
- **Live task list** — per-task progress pushed over SSE, cancel anytime
- **Chat browser** — list your dialogs, export messages to JSON, pick files out of a group and download them directly
- **Built-in diagnostics** — DNS, all five Telegram DCs, system clock skew
- **Dark / light theme, Chinese / English UI**

Single static exe. No Go, Node, runtime, or DLL install needed. It renders through WebView2
when available and falls back to your default browser when it is not — it never crashes on
a machine without the runtime.

<table>
<tr>
<td width="50%"><img src="docs/img/winui-chats.png" alt="Chats page"></td>
<td width="50%"><img src="docs/img/winui-upload.png" alt="Upload page"></td>
</tr>
<tr>
<td><img src="docs/img/winui-settings.png" alt="Settings page"></td>
<td><img src="docs/img/winui-doctor.png" alt="Doctor page"></td>
</tr>
</table>

## Download

Grab a build from [Releases](https://github.com/RuSheng920/tdl-gui/releases):

| File | What it is |
| --- | --- |
| `tdl-setup-x64.exe` | **Installer.** Wizard, choose install path, Start Menu / desktop shortcuts, proper uninstall entry under Settings → Apps. Needs admin. |
| `tdl-portable-x64.zip` | **Portable.** One exe in the zip. Extract anywhere, run, delete the folder to uninstall. Writes nothing to the registry. |
| `tdl.exe` | The original CLI, with all upstream subcommands (`login` / `dl` / `up` / `chat` / `forward` / `migrate` / `doctor` …). |

The GUI and CLI binaries inside both packages are built from the same source — the only
difference is how they get onto your machine.

Requires Windows 10/11 x64.

### Verifying a download

Each build ships `SHA256.txt`. Compare with:

```bat
certutil -hashfile tdl-gui.exe SHA256
```

Do not trust sizes or hashes copied into documentation — they change with every build.

## Build from source

```bash
bash scripts/build-win.sh
# -> dist/tdl-gui.exe  (GUI, Windows subsystem, no console window)
# -> dist/tdl.exe      (CLI, console subsystem)
```

The script cross-compiles both binaries, stamps version info from `VERSION` into the PE
resources, and fails the build if `FileVersion` / `ProductVersion` do not match.
The installer additionally needs [`makensis`](https://nsis.sourceforge.io/) on PATH.

## Documentation

- [Windows GUI guide](docs/windows-gui.md) — usage, exit behaviour, tray, data directory, window-vs-browser fallback, architecture, and exactly what was and was not verified
- [Upstream tdl docs](https://docs.iyear.me/tdl/) — everything about the CLI itself

## Features (inherited from upstream)

- Single file start-up
- Low resource usage
- Takes up all your bandwidth
- Faster than official clients
- Download files from (protected) chats
- Forward messages with automatic fallback and message routing
- Upload files to Telegram
- Export messages / members / subscribers to JSON

## Preview

Speed in the preview below already hits the proxy's limit, and **the speed depends on
whether you are a premium user**.

![](docs/assets/img/preview.gif)

## Credits and authorship

**Upstream** — [iyear/tdl](https://github.com/iyear/tdl) by [iyear](https://github.com/iyear)
and its [contributors](https://github.com/iyear/tdl/graphs/contributors). Copyright on the
original codebase remains theirs. This fork is based on upstream commit `70c561c`.

**This fork** — Copyright (C) 2026 RuSheng920. The following is new work written
for this repository, not inherited from upstream:

- the entire Windows desktop GUI (`gui/`, `gui/web/`, `main_gui.go`, `cmd/gui.go`) — the
  HTTP/SSE API, the task scheduler, the chat browser, the media pipeline, the embedded web
  front end and its i18n
- `cmd/doctor.go` and `core/util/netcheck` (DC reachability, DNS and clock-skew diagnostics)
- `core/downloader/chunk.go` (chunk-level accounting) and the downloader changes built on it
- `pkg/prompt` and `app/login/preflight.go` (non-interactive prompt plumbing, pre-login checks)
- the Windows packaging chain: `assets/win/rsrcgen` (PE resources generated from `VERSION`),
  `packaging/win/installer.nsi`, `scripts/build-win.sh`, `scripts/build-setup.sh`
- every `*_test.go` listed in `NOTICE` section 2

Per-file headers state which of the two applies: files created here carry
`SPDX-License-Identifier: AGPL-3.0-or-later` and a fork copyright, files modified from
upstream additionally carry the upstream copyright and an "as changed" notice.

See [NOTICE](NOTICE) for the full file-level inventory.

## LICENSE

AGPL-3.0-or-later — see [LICENSE](LICENSE) and [NOTICE](NOTICE).

Because this is AGPL-3.0, anyone who runs a modified version as a network service must
offer its source. The GUI points at this repository for exactly that reason.
