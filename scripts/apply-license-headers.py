#!/usr/bin/env python3
"""给本 fork 的每个 .go 文件补 AGPL-3.0 版权头。

两类文件分别处理：
  * 本 fork 原创（上游不存在）→ 全新版权头，SPDX: AGPL-3.0-or-later
  * 上游文件被本 fork 改过     → 保留上游版权 + 加「已修改」声明（AGPL §5(a)）

third_party/ 下的文件是别人的 MIT 代码，一律不碰。

用法：
    python scripts/apply-license-headers.py            # 写文件
    python scripts/apply-license-headers.py --check     # 只检查，不改
"""
from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

UPSTREAM = "70c561c0a6d44d8d7fffdea14988fc4104bc56d2"
FORK_OWNER = "RuSheng920"
YEAR = "2026"

MARKER = "SPDX-License-Identifier"

ORIGINAL_HEADER = f"""\
// Copyright (C) {YEAR} {FORK_OWNER}
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later
"""

MODIFIED_HEADER = f"""\
// Copyright (C) iyear and contributors — upstream tdl (AGPL-3.0).
// Copyright (C) {YEAR} {FORK_OWNER} — changes for the tdl-gui fork.
//
// Modified by {FORK_OWNER} in {YEAR} for tdl-gui: see NOTICE section 4.
// Upstream: https://github.com/iyear/tdl (fork point {UPSTREAM[:7]}).
//
// SPDX-License-Identifier: AGPL-3.0-or-later
"""


def git(*args: str) -> str:
    return subprocess.run(
        ["git", *args], cwd=ROOT, check=True, capture_output=True, text=True
    ).stdout


def changed_go_files() -> tuple[list[Path], list[Path]]:
    """返回 (新增的 .go, 改过的 .go)，都排除 third_party。"""
    out = git("diff", "--name-status", f"{UPSTREAM}..main")
    added, modified = [], []
    for line in out.splitlines():
        parts = line.split("\t")
        if len(parts) < 2:
            continue
        status, path = parts[0][0], parts[-1]
        if not path.endswith(".go") or path.startswith("third_party/"):
            continue
        if status == "A":
            added.append(Path(path))
        elif status == "M":
            modified.append(Path(path))
    return sorted(added), sorted(modified)


def insert_header(path: Path, header: str) -> bool:
    """把 header 插到文件最前面（build tag / package 之前），返回是否改动。"""
    text = path.read_text(encoding="utf-8")
    if MARKER in text.split("package ", 1)[0]:
        return False  # 已经有头，幂等
    path.write_text(header + "\n" + text, encoding="utf-8", newline="\n")
    return True


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--check", action="store_true", help="只报告缺头的文件，不改")
    args = ap.parse_args()

    added, modified = changed_go_files()
    targets = [(p, ORIGINAL_HEADER) for p in added] + [(p, MODIFIED_HEADER) for p in modified]

    missing = []
    for rel, header in targets:
        path = ROOT / rel
        if not path.is_file():
            print(f"跳过（已删除）: {rel}", file=sys.stderr)
            continue
        head = path.read_text(encoding="utf-8").split("package ", 1)[0]
        if MARKER in head:
            continue
        missing.append(rel)
        if not args.check:
            insert_header(path, header)

    if args.check:
        if missing:
            print(f"{len(missing)} 个文件缺版权头：")
            for rel in missing:
                print("  " + str(rel))
            return 1
        print(f"全部 {len(targets)} 个文件都有版权头")
        return 0

    print(f"原创 {len(added)} 个 / 修改 {len(modified)} 个，本次写入 {len(missing)} 个")
    return 0


if __name__ == "__main__":
    sys.exit(main())
