#!/usr/bin/env python3
"""Dependency-policy gate (AGENTS.md "Dependency policy").

Fails when:
  * a dependency declaration (root [workspace.dependencies], or a crate dep
    not inherited via `workspace = true`) has no `# reason` comment on the
    same line or the line above;
  * andre-core pulls TUI/async crates (ratatui, crossterm, tokio), directly
    or transitively;
  * a crate we deliberately replaced in-tree is reintroduced (BANNED);
  * ratatui/crossterm are vendored or patched ([patch] / vendor/).
"""
from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
MANIFESTS = ["Cargo.toml", "andre-core/Cargo.toml", "andre/Cargo.toml"]
DEP_SECTIONS = re.compile(r"^\[(workspace\.)?(dev-|build-)?dependencies\]$")
CORE_FORBIDDEN = {"ratatui", "crossterm", "tokio"}
# Replaced by thin in-tree code; see the comments in Cargo.toml.
BANNED = {
    "dirs": "andre/src/paths.rs",
    "thiserror": "andre-core/src/error.rs",
    "anyhow": "andre_core::Result",
    "clap": "hand-rolled parser in andre/src/main.rs",
    "serde_yaml": "archived; use serde_yaml_ng",
    "serde_yml": "deprecated; use serde_yaml_ng",
    "assert_cmd": "env!(\"CARGO_BIN_EXE_andre\") + std::process::Command",
    "predicates": "plain assert!",
}

errors: list[str] = []

for rel in MANIFESTS:
    lines = (ROOT / rel).read_text().splitlines()
    section = None
    for i, line in enumerate(lines):
        s = line.strip()
        if s.startswith("["):
            section = s if DEP_SECTIONS.match(s) else None
            if s == "[patch]" or s.startswith("[patch."):
                errors.append(f"{rel}:{i+1}: [patch] sections are not allowed")
            continue
        if not section or not s or s.startswith("#"):
            continue
        name = re.match(r"([A-Za-z0-9_-]+)\s*=", s)
        if not name:
            continue
        if re.search(r"workspace\s*=\s*true|path\s*=", s):
            continue  # reason lives on the [workspace.dependencies] entry
        prev = lines[i - 1].strip() if i else ""
        if "#" not in s and not prev.startswith("#"):
            errors.append(f"{rel}:{i+1}: `{name.group(1)}` needs a one-line `# reason` comment")

if (ROOT / "vendor").exists():
    errors.append("vendor/ directory found: do not vendor dependencies")

meta = json.loads(
    subprocess.run(
        ["cargo", "metadata", "--format-version", "1", "--locked"],
        cwd=ROOT, capture_output=True, text=True, check=True,
    ).stdout
)
pkgs = {p["id"]: p for p in meta["packages"]}
nodes = {n["id"]: n for n in meta["resolve"]["nodes"]}
members = set(meta["workspace_members"])

for mid in members:
    for d in pkgs[mid]["dependencies"]:
        if d["name"] in BANNED:
            errors.append(
                f"{pkgs[mid]['name']}: `{d['name']}` is banned ({BANNED[d['name']]})"
            )

core = next(m for m in members if pkgs[m]["name"] == "andre-core")
seen, stack = set(), [core]
while stack:
    nid = stack.pop()
    for dep in nodes[nid]["deps"]:
        if any(k["kind"] is None for k in dep["dep_kinds"]) and dep["pkg"] not in seen:
            seen.add(dep["pkg"])
            stack.append(dep["pkg"])
leaked = sorted({pkgs[p]["name"] for p in seen} & CORE_FORBIDDEN)
if leaked:
    errors.append(f"andre-core must stay TUI-free but depends on: {', '.join(leaked)}")

if errors:
    print("dependency policy:", *errors, sep="\n  ", file=sys.stderr)
    sys.exit(1)
print("dependency policy OK")
