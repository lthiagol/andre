# Smoke tests

Trying andre by hand in the mocked world, by the user or by an agent. It finds what tests miss: a screen that looks wrong,
a confusing message, a slow key.

```sh
make demo                               # andre in a fresh world
make demo SCENARIO=conflict             # from another starting state
make demo-shell MACHINE=server          # a shell there, with andre on PATH
```

The world is in `.demo/` and is built again on every start, so anything in it can be broken. `HOME` is a fake one,
and `ANDRE_MACHINE` gives the machine its made-up name.

| Scenario | Starts with |
|----------|-------------|
| `synced` | both machines linked to their profile |
| `empty` | no repo on workbench yet: only its own files and the old repo |
| `conflict` | workbench: a different file, an equal file and a missing link |
| `links` | workbench: a linked folder, a stale link and one into the old repo |
| `clash` | the desktop profile holds two packages with the same file |
| `secret` | workbench: fake secrets in home and, not committed, in the repo |
| `git-conflict` | server pushed a line that workbench also changed |

## For agents

- In Rex: open the demo in a new tab without taking the focus, send keys, capture the screen, and close the tab when done.
- Never run `make run` or `make install` for a smoke test: they work on the real home.
- One world at a time: a second `make demo` replaces the first one's `.demo/`.
- Report what you did, what you saw and what looked wrong. A bug found here gets an end-to-end test with its fix.

## Checks

Each feature adds its lines here. Do them at 80x24, 60x20 and as wide as your screen: every size is filled to the edges.

**Commands** (`make demo-shell`)

- [ ] `andre --version` prints the version on both machines.
- [ ] `synced`: `andre status` says in sync, exit 0. `conflict`: it names the three files, exit 1.
- [ ] `conflict`: `andre stow` stops at the conflict; with `--conflicts=repo` it links and names the backup.
- [ ] `synced`: `andre use server`, then `andre use workbench`: status is in sync after each.
- [ ] `empty`: `andre init --clone <remote>` and `andre use workbench` set the machine up.
- [ ] `conflict`: `andre stow --dry-run --conflicts=repo` changes nothing; the same with `--plan <id>` instead of `--dry-run` applies it; the same id again is refused, exit 2.
- [ ] `synced`: change a linked file; `andre sync --dry-run`, then `--plan <id>` sends it. After another change that id is refused.
- [ ] `synced`: `andre use server`, then `andre undo --dry-run` and `--plan <id>`: every link is as before, and `andre log` has both.
- [ ] `synced`: `andre package new tools`, `andre profile edit base --add-package tools`, `andre stow`; then `andre package delete tools --dry-run` names the profile and the trash.
- [ ] `synced`: `andre import ~/.inputrc --to readline --dry-run`, then with `--plan <id>`: the file is a link, status is in sync, and `andre undo` puts it back.
- [ ] `conflict`: `andre diff` shows the difference and exits with 1; `andre move ~/.profile --to git` and `andre undo`.
- [ ] `synced`: `andre local git --name tower --dry-run`, then with `--plan <id>`: `git config` reads a value from `~/.gitconfig.local`, and `andre undo` puts all back.
- [ ] `synced`: change a linked file: `andre status` says that it waits for a sync, and nothing after `andre sync --yes`.
- [ ] `--json` with any of them prints one object and asks nothing.
- [ ] `andre skill install`, twice: it writes the file, then says that it is already there.

**Machine**

- [ ] `empty`: the first run opens the repo, or makes one, by keys and by mouse.
- [ ] `conflict`: enter on ghostty shows the diff; keep repo, apply, and the toast names the backup.
- [ ] `synced`: unstow and stow btop, then replace the link (`cp` the file, change the copy, `mv` it over the link): Machine says "changed", enter
      shows both versions, and after apply the repo has yours.
- [ ] `links`: "Stow all" leaves nothing to fix.
- [ ] `p` changes the profile, `t` the theme; both are still there after a restart.
- [ ] Holding enter never applies a plan.
- [ ] `h` shows the changes of today, the newest first; each has its links and its backup. Enter undoes one after a review, and it is dimmed after that;
      on a sync it says why not.

**Packages**

- [ ] New, rename, delete: the links follow, and the toast names the trash.
- [ ] Stow and unstow two marked packages; unstow leaves copies when asked to.

**Profiles**

- [ ] New profile from another one, add and drop a package, save; the comments in `andre.yml` are still there.
- [ ] A clash is shown before saving. Leaving with unsaved changes asks.

**Files**

- [ ] `empty`, after making a new repo: mark files in the home, import them into a new package, apply: they are links now.
- [ ] Import a package from `~/old-dotfiles`.
- [ ] `secret`: the import asks about each secret and leaves them out by default.
- [ ] Cancel the review after an import: the package is as it was.
- [ ] In `make demo-shell`, `kill -9` andre during that review: `andre status` names the copies, and Take out on Machine removes them.

**Sync**

- [ ] `synced`: change a linked file, sync from the TUI, and see it arrive with `andre sync` on the server.
- [ ] `git-conflict`: sync says that nothing was pushed and how to go on.
- [ ] `secret`: the secret is not committed without a yes.
