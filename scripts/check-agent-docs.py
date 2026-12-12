#!/usr/bin/env python3
"""Fail when agent-facing docs reference things that no longer exist.

Checks:
  * AGENTS.md only: inline-backticked repo paths (outside fenced blocks)
    exist; short forms like `ui/toast.rs` must match the tail of a tracked
    file (user-facing docs contain example paths, so they are skipped);
  * every `make <target>` names a target defined in the Makefile;
  * every `--test <name>` names an integration-test binary in some crate;
  * every integration-test binary is run by one of the Makefile test tiers
    (test-unit/test-tui/test-e2e), so `make test` cannot silently skip it.
"""
from __future__ import annotations

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).resolve().parent.parent
DOCS = ["AGENTS.md", "REFERENCE.md", "ROADMAP.md"]
EXTS = (".rs", ".md", ".toml", ".py", ".sh", ".yml", ".yaml", ".txt", ".json")
SKIP_CHARS = set("<>*$~%{} ")

tracked = subprocess.run(
    ["git", "ls-files"], cwd=ROOT, capture_output=True, text=True, check=True
).stdout.split()
tracked_set = set(tracked)
dirs = {str(Path(p).parent) + "/" for p in tracked} | {
    "/".join(p.split("/")[: i + 1]) + "/" for p in tracked for i in range(p.count("/"))
}

makefile = (ROOT / "Makefile").read_text()
targets = set(re.findall(r"^([A-Za-z0-9_-]+):", makefile, re.M))
test_bins = {
    p.split("/")[2].removesuffix(".rs")
    for p in tracked
    if re.match(r"^[^/]+/tests/[^/]+(\.rs|/mod\.rs)$", p)
}


def path_ok(tok: str) -> bool:
    tok = tok.rstrip("/") if tok.endswith("/") else tok
    if tok in tracked_set or tok + "/" in dirs:
        return True
    # short form, e.g. `ui/toast.rs` or `components/mod.rs`
    return any(p.endswith("/" + tok) for p in tracked) or any(
        d.endswith("/" + tok + "/") for d in dirs
    )


errors: list[str] = []
for doc in DOCS:
    path = ROOT / doc
    if not path.exists():
        continue
    in_fence = False
    for n, line in enumerate(path.read_text().splitlines(), 1):
        if line.lstrip().startswith("```"):
            in_fence = not in_fence
        cmds = re.findall(r"`make ([a-z][a-z0-9-]*)", line)
        if in_fence:
            cmds += re.findall(r"^\s*(?:\$ )?make ([a-z][a-z0-9-]*)", line)
        for t in cmds:
            if t not in targets:
                errors.append(f"{doc}:{n}: `make {t}` is not a Makefile target")
        for t in re.findall(r"--test (\w+)", line):
            if t not in test_bins:
                errors.append(f"{doc}:{n}: `--test {t}` has no tests/{t}.rs")
        if in_fence or doc != "AGENTS.md":
            continue
        for tok in re.findall(r"`([^`\s]+)`", line):
            if tok.startswith(("http", "-", "/")) or SKIP_CHARS & set(tok):
                continue
            looks_like_path = "/" in tok or (
                tok.endswith(EXTS) and re.fullmatch(r"[A-Za-z0-9_.-]+", tok)
            )
            if not looks_like_path or not re.fullmatch(r"[A-Za-z0-9_./-]+", tok):
                continue
            if "/" not in tok and tok not in tracked_set:
                # bare file name: must exist somewhere in the tree
                if not any(Path(p).name == tok for p in tracked):
                    errors.append(f"{doc}:{n}: `{tok}` not found in the repo")
                continue
            if "/" in tok and not path_ok(tok):
                errors.append(f"{doc}:{n}: `{tok}` does not exist")

tier_text = "".join(
    re.findall(r"^test-(?:unit|tui|e2e):\n((?:\t.*\n)+)", makefile, re.M)
)
for b in sorted(test_bins):
    if not re.search(rf"--test {b}\b", tier_text) or not re.search(rf"[(|]{b}[|)]", tier_text):
        errors.append(f"Makefile: test binary `{b}` is missing from a test-unit/tui/e2e tier")

if errors:
    print("agent-doc drift:", *errors, sep="\n  ", file=sys.stderr)
    sys.exit(1)
print(f"agent docs OK ({', '.join(d for d in DOCS if (ROOT / d).exists())})")
