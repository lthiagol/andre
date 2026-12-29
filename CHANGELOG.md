# Changelog

Finished work, moved here from `TODO.md`. On a tag, Unreleased becomes that version.

## Unreleased

## v2.1.1 - 2026-12-29

- andre has a license (MIT) and a Homebrew formula, so a release can be published to GitHub and `brew install lthiagol/tap/andre`.
- The README says what andre does and how to install it, with new pictures. `make screenshots` checks for its font and also takes one of History.
- The machines of the demo world have neutral names: `make demo` is on `workbench`, and `MACHINE=server` stays.

## v2.1.0 - 2026-12-26

- The size of a folder on the Files tab leaves out andre's own files also when the home is behind a link.
- A new package or profile name cannot have a comma, since commands take lists of names with commas. Names that are there already keep working.
- `andre local <package>`: a file of this machine only, for git, ssh, bash, zsh, tmux or ghostty. The shared file gets the program's own include,
  and the second file is in a small package such as `git-tower`, in the profile of this machine.
- Machine and `andre status` say what waits for a sync, and when the last one was.
- `andre sync --leave-out <path>` keeps a file or folder out of the commit, as in the interface. A test now fails when the interface can do
  something that no command does.
- `andre import`: copies files into a package and links them, as on the Files tab. `--dry-run` says all of it before anything is copied.
- `andre files`, `diff`, `move`, `take-out` and `fix`: look into a folder, compare a file with the repo's, put files in another package or take them
  out, and end a stopped rename, move or import.
- `andre package` and `andre profile`: list, show, new, rename and delete, and `profile edit`, with the same review, `--dry-run`, `--plan` and `--json`
  as the other commands.
- `andre init --dry-run` says what init would create, clone or open, and changes nothing.
- Keep: when a program replaces a link with a file of its own, andre says so, and `andre keep` or enter on Machine takes the new version into the repo
  after a review. Before, it was a plain conflict.
- Undo: `andre undo [id]`, or enter on a change in History, takes a change back after a review: links, renames, moves, profiles, imports, and deleted
  packages from the trash. What it cannot take back it refuses, with the reason.
- History, `h` on Machine: the same list as `andre log`, with the details of each change.
- `andre log`: what andre changed on this machine, when, and from the interface or a command. With an id it shows one change.
- `andre skill` prints a guide for agents, and `andre skill install` adds it to the skills folder of the home.
- `sync`: `--dry-run` shows what it would do and a plan id, `--plan <id>` does exactly that, and `--json` says all of it. `init` has `--json` too.
- Sync, also in the interface, stops when the branch, its last commit or a git remote changed after you looked. Before, it could go to another place.
- `--json` for `status`, `use`, `stow` and `unstow`: one object on stdout, for scripts and agents, also for an error.
- `use`, `stow` and `unstow`: `--dry-run` shows a plan id, and `--plan <id>` applies that plan without a question, only when nothing changed since.

## v2.0.0 - 2026-12-24

- andre is written again from scratch, in Go.
- Makefile and CI: `make help` lists the targets, `make run` runs andre without installing it, and `make clean` only empties this repo's Go cache.
- A mocked world with two fake machines, a git remote and an old dotfiles repo: `make demo` and `make demo-shell` to try things by hand, `make test-e2e` for the tests.
- andre reads `andre.yml` (packages, profiles with includes, ignore patterns), a stow repo without one, and this machine's own `config.yml`. It keeps your comments when it saves.
- `andre status`, `use`, `stow` and `unstow`: every change is shown first, conflicts ask, replaced files go to a backup, and a change that fails, is stopped or is killed is undone. The links are the ones GNU Stow makes, checked by a test that runs both.
- `andre init` starts a new repo, clones one or opens one on this disk. It never writes into a repo that has other content.
- The full-screen interface, by keys or mouse at any size, with eight themes: Machine, Packages, Profiles and Files.
- Packages: new, rename, delete (into a trash), stow and unstow. Profiles: new, edit, rename, delete and use, with the effect on this machine beside it.
- Files: mark files in your home or an old repo and import them into a package. andre checks for secrets and junk, copies, then swaps the originals for links.
- When andre is killed during the review of an import, `andre status` and Machine name the copies that are left, and Machine takes them out.
- Files: enter right after typing a source folder no longer gets lost while andre looks for the folders.
- Sync, as a screen and as `andre sync`: commits what you chose, pulls and pushes. It never forces a push, and a conflict leaves your files as they were.
- Sync again on a conflict that is not resolved yet: andre says once, not twice, that your files are as they were.
- A sync that pulled and then conflicts no longer says that your files are as they were.
- Take out, on a stopped import, opens a review that is called Take out and not Delete.
- Finish: enter on a stopped rename or move, on Machine, opens its review and ends it. A stopped move with a link to a file that had moved already can be ended too.
- A profile that lists a package that is not in the repo no longer blocks `use` and `stow`: andre names it and links the rest. It still refuses when all are missing.
- On a Mac, the TUI now also looks every 5 seconds: the system does not tell it when a link is removed or replaced by a file.
- `make ci` and `make test-e2e` pass on a Mac (macOS 27), the swap of two names included.
- The smaller rules of the design are confirmed.
- The smoke pass is finished: the `secret` scenario, a sync that arrives on the other machine, `andre init --clone` and the theme after a restart were tried by hand.
- A user guide, `docs/GUIDE.md`, and screenshots that `make screenshots` takes again.
