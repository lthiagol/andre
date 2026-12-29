# andre in Go: design

Status: **approved and built**; progress is in [`ROADMAP.md`](../../ROADMAP.md). Screens: [`../sketches/tui.txt`](../sketches/tui.txt) (edit freely, notes after `>>`).

Goal: andre takes over the whole job: it builds a clean dotfiles repo from the files you use, keeps each machine linked to it,
and syncs it. No Makefile, stow or sync script is needed.

## Decisions

| # | Decision | From |
|---|----------|------|
| 1 | Go, Bubble Tea v2, Lip Gloss v2 | user |
| 2 | Variants are separate packages: `starship`, `starship-lite` | user |
| 3 | One active profile per machine, plus extra packages. Profiles can include profiles | user |
| 4 | One native engine, compatible with GNU Stow's layout and relative links. No stow backend | user |
| 5 | Git: status, and one Sync action (commit, pull, push) that replaces `dotfiles-sync`. No other git writes | user |
| 6 | Links single files, never folders | assumed |
| 7 | Profiles are stored in `andre.yml` in the dotfiles repo, not in a `profiles/` folder, which would look like a package | proposed |
| 8 | You start a clean repo and bring files in from home or an old repo. andre does not repair old repos | user |
| 9 | Four tabs by thing (Machine, Packages, Profiles, Files), not one screen per operation | proposed |
| 10 | Libraries: Bubble Tea, Bubbles, Lip Gloss, x/ansi, Chroma for previews, fsnotify, yaml v4; cvt and pty for tests, VHS for screenshots. Always the latest release. Not Huh, Log, Gum, Wish, Fang, Glamour or teatest | user |

## Model

- **Package**: a folder that mirrors your home, usually one app. Every folder in the packages folder is one, except dot-folders.
- **Profile**: a named list of packages, plus the profiles it includes.
- **Machine**: a computer with one active profile and maybe some extras.

In the dotfiles repo, shared by every machine:

```yaml
# andre.yml
packages: .                      # where the packages are, relative to this file
ignore: [.DS_Store, __pycache__] # on top of stow's ignore rules
profiles:
  base:      { packages: [bash, git, ssh, nvim] }
  desktop:   { includes: [base], packages: [starship, ghostty] }
  workbench: { includes: [desktop], packages: [aerospace] }
  notebook:  { includes: [desktop] }
  server:    { includes: [base], packages: [starship-lite, tmux] }
```

On each machine, never in the repo:

```yaml
# ~/.config/andre/config.yml
repo: ~/dotfiles
profile: workbench
extras: [btop]
theme: catppuccin-macchiato
icons: nerd
```

- Two packages that provide the same file cannot be in one profile. andre names both packages and the file, and blocks the stow.
- Edits to `andre.yml` keep its comments.
- An include loop or an unknown package is an error on that profile; the others still work.

## State of a file

| State | Meaning | Stow does |
|-------|---------|-----------|
| linked | The link points to the package's file | nothing |
| missing | Nothing is there | links it |
| same | A real file with the same content | replaces it with the link |
| conflict | A real file with other content, or a link to somewhere else | asks |
| folded | A parent folder is one link into the repo | makes a real folder with file links |
| stale | A link into the repo whose file is gone | removes it |

A package shows its worst state. The machine is **in sync** when its profile and extras are all linked and nothing else is.

## Every change is a plan

1. **Plan**: list each link to make, remove or replace. Nothing is written.
2. **Review**: the plan is shown, conflicts first. It cannot run with an unanswered conflict.
3. **Apply**: each file is checked again just before it changes. If a step fails, the steps already done are undone.

- A conflict has three answers: **keep repo** (back up the live file, then link), **keep mine** (copy the live file into the package, then link) or **skip**. The diff is on screen.
- Replaced files go to `~/.local/state/andre/backup/<time>/`.
- Unstow removes only links that point into the repo. It can leave a real copy of each file.
- Dry run is not a mode: the review is the dry run.

## Actions

| Action | What it does |
|--------|--------------|
| New package | Asks a name; starts empty or from the files marked in Files |
| Import | Copies files into a package, checks the copy, then swaps each original for a link. "Copy only" leaves the original |
| Stow / unstow a package | Outside the active profile it becomes an extra. Unstowing one from the profile shows the machine as out of sync |
| Rename / delete a package | Updates the profiles and links. Delete says which profiles use it, and unstows it here first |
| New / edit / rename / delete a profile | Edit marks packages and includes; inherited ones say where they come from |
| Stow a profile | Makes it the active one: unlinks what leaves, links what comes, keeps the extras |
| Unstow a profile | Removes its links; the machine has no active profile. Extras stay |

Import warns before copying private keys, `.env` files and similar, and refuses sockets and andre's own `config.yml`.

## Starting

The first run offers three ways in:

- **New repo**: asks for a folder and an optional git remote, then creates the repo, `andre.yml`, a `.gitignore` for secrets and caches, and a `base` profile.
- **Clone**: asks for a git URL and a folder, then for this machine's profile. This is the way in on every other machine.
- **Open**: uses a stow-style repo already on disk. Without an `andre.yml`, each folder shows as a package.

### Bringing files in from an old repo

- Files can show home, an old repo or any other folder as the source. Imports always copy; the import never changes the old repo.
- Files in another git repo are only copied, and the new package starts in no profile. Stowing it later replaces them by links, and the review names that repo.
- While a review of an import is open, `import-*` in the state folder lists its copies. A list that no andre holds is a stopped import.
- A file in home that is a link into the old repo is imported by its content, then the link is pointed at the new package.
- From an old repo, a whole package folder can be marked and imported, keeping its paths.
- Machine lists the links that still point to the old repo. When there are none, it can be archived.

### Keeping it clean

These are checked on import and shown on the package or profile afterwards:

- a file that another package already has: allowed for a variant, with a warning
- junk such as caches and editor backups: skipped
- a possible secret: needs a separate yes
- a package in no profile, or an empty one: shown as a note

## Sync

1. Shows the changed files and a commit message you can edit. Possible secrets are flagged and need a separate yes.
2. Commits the files left ticked, pulls with rebase, then pushes.
3. Shows which links the pull made out of date, as a plan to review.

- Your commits are replayed on the new ones in a temporary folder. On a conflict your files were never touched, nothing is pushed, and andre shows the git commands that resolve it.
- A pull changes linked files at once, because your home links to the repo.
- A pull runs no checkout, merge or rewrite hooks. When it replays your commits, only prepare-commit-msg and commit-msg run.
- A file saved in the moment the pull writes it can be lost. That takes milliseconds, longer with a slow filter such as git-lfs.
- It never force-pushes, switches branch or runs without being asked. `andre sync` does the same from a shell.

## Smaller rules

Chosen while building, where the design was silent, and confirmed by the user on 2026-12-24.

**Repo and config**

- An `ignore` pattern is a glob: on the name or, with a slash in it, on the path.
- `andre.yaml` is an error, so that two files never compete. So are repeated keys and a packages folder outside the repo.
- A new repo starts with the profile `base`, and it is active.
- `init` never writes into a repo that has other content.
- `config.yml` is never written through a link that leads into a git or dotfiles repo.

**Links**

- Folders that an unstow empties stay. `.ssh` and `.gnupg` are made with mode 0700.
- A real file with the same content also goes to the backup before it becomes a link.
- A dead link is stale only at the exact place where andre or stow would have put it.
- Without an active profile, `stow` reports leftover links and never removes them.
- A package that a profile lists and the repo has not is skipped and named; use and stow link the rest, and status stays out of sync.
  They still refuse when all packages of the profile are missing (a wrong branch would empty the home), or when a missing one is there under another name.
- Your own link that reaches a package through another link stays. While there is one, take out, rename, move and delete are refused.

**Packages and files**

- Rename copies first and removes last. Rename, move and delete are refused when another file of the repo links to the package.
- A deleted package goes to the trash in the state folder.
- Import needs a disk with hard links. The state folder cannot be inside the repo.
- "Keep mine" on a file that may be a secret needs its own yes, `--allow-secrets` in the commands.
- A profile with an error cannot be saved in the TUI. Ctrl+c drops unsaved profile edits.

**Sync**

- Possible secrets start unticked.
- It refuses when there are unpushed merge commits and the remote is ahead. It never stashes.
- Commits that the remote dropped are named and never pushed back. Submodules are only flagged.
- Reading the git status stops after 5 seconds.

## TUI

- **Header**, on every screen: `A.N.D.R.E.` and its version on the left (the command stays `andre`), the machine and its state on the right; the tabs are the row below.
  Under 24 rows the header and the tabs share one row, and the version is only in help (`?`). `andre --version` prints it too.
- **Fills the whole terminal**, at any size: no maximum width, no centred column, no empty band at the side or the bottom.
  Panels stretch to both edges and the key bar is on the last row. Extra rows go to the lists, extra columns to the detail.
  From about 160 columns the space becomes a third column (such as the preview or diff beside the files), not wider blanks.
  Only small dialogs are smaller than the screen, and they are drawn on top of it. A test checks every screen from 80x24 to 320x85.
- Starts on **Machine**: profile, link state, what needs you, and the repo with its Sync button.
- **Packages** and **Profiles**: list on the left, detail on the right, actions as buttons under the detail.
- **Files**: the source on the left (home, an old repo or a folder), a package on the right, preview below. Each home file shows whether a package already has it.
  - Opens on dotfiles only, without caches, history and sockets; `.` shows everything.
  - It imports, moves files between packages, takes files out, diffs and opens `$EDITOR`. It is not a general file manager: it never deletes or renames other files in your home.
- Live: file changes refresh the screen without a key. Scans never block it.
- Every action has a key and a button. A click selects; a change always goes through the review.
- From change-gate: colours by role, icons by role with a Unicode set, fixed grid, rounded panels, solid buttons, dimmed key bar.
- Themes: the eight of today (default, dracula, four catppuccin, nord, gruvbox). `t` opens a picker that previews as you move.
- Under 80 columns: one column, list then detail.

## Command line, for servers and scripts

```text
andre                      the TUI
andre status               profile, state per package; exit 1 when out of sync
andre use <profile>        make a profile active and stow it
andre stow [package...]    no package: bring the machine in line with its profile
andre unstow <package...>
andre init [folder]        a new repo; --clone <url> for an existing one
andre sync [-m message]    commit, pull, push, then the plan
```

`--dry-run` prints the plan. `--yes` skips the question, but still stops on a conflict.

### For agents

Approved by the user on 2026-12-24: every action of the TUI gets a command, so that an agent can do the work while the user watches
in the TUI. `andre` alone stays the TUI. The commands are thin: all logic is in `internal/app`, shared with the TUI.

```text
andre skill                the guide for agents; andre skill install adds a small skill file that points to it
andre diff [file]          andre fix          finish or clean up what was stopped
andre package list|show|new|rename|delete     andre profile list|show|new|edit|rename|delete
andre files [folder]       andre import <file...> --to <package>       andre move       andre take-out
```

- **`--json`** on every command: exactly one object on stdout, also for an error, with `schema` (1), `command` and `exit`. Texts for people
  stay on stderr. Paths are absolute, but those of `sync` are relative to the repo; names are snake_case, lists are never null. A field can be added; one that changes or goes raises `schema`.
- **Plan id**: `--dry-run` gives an id made from the plan: its steps, its answers, its warnings, what is saved in `config.yml`, and what is now
  at each path of the home and in each package file it names.
  The same command with `--plan <id>` works the plan out again and applies it without a question only when the id is the same. Else nothing is
  changed. Nothing is stored. It is no yes to secrets: that stays `--allow-secrets`.
- **Every command that changes something has `--dry-run` and `--plan <id>`**, also one that only changes the repo or andre's own files.
- **No hidden question**: without a terminal, or with `--json`, a command that needs an answer stops and names the flag.
- The guide tells an agent to ask the user before `--allow-secrets`, `--conflicts` and a delete. andre cannot tell who typed a flag.
- A test fails when the TUI has an action without a command.

## Code

| Package | Holds |
|---------|-------|
| `cmd/andre` | flags and commands |
| `internal/repo` | `andre.yml`, packages, profiles, ignore rules |
| `internal/machine` | the local `config.yml` |
| `internal/link` | scan, plan, apply, undo |
| `internal/importer` | copy, check, swap; secret and junk checks |
| `internal/git` | status, clone and sync, through the `git` command |
| `internal/ui` | the TUI; calls the packages above, holds no file logic |

## Tests

- **Unit**: the engine and profile cases come first.
- **Same as stow**: the same packages are stowed by andre and by `stow --no-folding` in temp folders, and the links compared.
- **Screens**: golden files at several sizes.
- **End to end**: the real `andre` binary in a mocked world, both as commands and as the TUI in a pseudo-terminal, with keys and clicks.

### The mocked world

`e2e/world` builds it, so tests, the demo and the screenshots all use the same one:

| Part | What it is |
|------|------------|
| `homes/workbench`, `homes/server` | two fake machines, each with its own home and `config.yml` |
| `remote.git` | a local bare repo as the git remote, so clone and sync run for real, offline |
| `homes/workbench/old-dotfiles` | a messy old repo to import from; in one scenario a link still points to it |
| Scenarios | empty machine, in sync, conflict, folded and stale links, clashing packages, a fake secret, a git conflict between the two machines |

- Each run gets its own `HOME`, XDG folders and git config. A test fails if a link in the world leads out of it.
- The world makes its links without andre, and a test checks them against `stow --no-folding`.
- `make demo` and `make demo-shell` open it to try things by hand: see [`docs/SMOKE.md`](../SMOKE.md).
- Every build step adds its scenarios, end-to-end tests and smoke checks. A step is done when they pass.

## Build order

The steps and their open work are in [`TODO.md`](../../TODO.md).

## Not in scope

Templates, secrets management, running install scripts, repairing old repos, other git writes (branches, history, merges), targets other than the home folder.
