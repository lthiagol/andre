# andre

andre keeps the user's dotfiles in one git repo and links them into their home. The user watches in the full-screen interface (`andre`
alone, which is not for you: it needs a terminal). You work with the commands below. The interface shows your changes by itself.

## The words

- **Package**: a folder of the repo that mirrors the home. `nvim/.config/nvim/init.lua` becomes `~/.config/nvim/init.lua`.
- **Profile**: a list of packages in `andre.yml`, for all machines. One is active on this machine, as `~/.config/andre/config.yml` says.
- **Extra**: a package that only this machine has, next to its profile.
- **Stow, unstow**: make or remove the links of a package.
- **In sync**: the profile and the extras are all linked, and nothing else is.

A linked file IS the file in the repo. To change a config, edit the file in the repo: `readlink -f ~/.config/nvim/init.lua` gives its path. The
program sees it at once, and only a sync is needed to send it. Do not use sed -i, mv or another tool that replaces a file on the path in the
home: the link becomes a real file and the repo never gets the edit. If that happened, `andre status` calls it `changed`, the newer text is the
user's file, and `andre keep` takes it into the repo. It calls it a conflict when andre does not know the link that was there.

## How to work

1. Look first: `andre status --json`.
2. Ask for the plan: the command with `--dry-run --json`. Nothing is changed.
3. Tell the user what the plan does, in a few words, when it is more than they asked for.
4. Apply that plan: the same command, with the same flags, and `--plan <id>` instead of `--dry-run`.
5. Look again: `andre status --json`.

`andre log` says what was changed, when and from where, also by the user in the interface.

A plan id is for one plan. When anything changed since, andre refuses with exit 2 and changes nothing: go back to step 2 and look at what is
different. Do not use `--yes` to get around that: it applies a plan that nobody saw. After two refusals, stop and tell the user.

## Undo

`andre undo` puts the newest change of the log back, or `andre undo <id>` the one with that id; a prefix of the id does when only one change has it.
It plans like the others: `andre undo <id> --dry-run --json`, then `andre undo <id> --plan <plan>`, where `<id>` is of the log and `<plan>` is the
`plan` that the dry run gave. Name the change by its id when you know it: the user may have made another one since.

Look at `entry` before you apply: its `title`, `time` and `from`. When it is not the change that the user means, or `from` is `tui` and they did not
name it, ask. A change that cannot be put back is refused with exit 2 and its reason in `error`; undo never goes on to an older one. When the reason
is that another change has to be undone first, do not do that on your own: tell the user which ones, and ask.

## Ask the user first

- **`--allow-secrets`**: always. Name the file, and what andre says about it. Never show what is in it.
- **`andre local`**: it adds an include to a shared file of the package and a package to the profile: say which file and which profile
  first. The file that it makes is for the user to fill in: do not write what goes there for them.
- **`andre import`**: name the files and the package, and say what goes into which profile. The copies go into the repo, which is pushed. Never
  `--allow-secrets` on your own: say which file and what andre says about it.
- **`--conflicts=repo` or `mine`**: say which files. `repo` puts the user's file in the backup and links the repo's. `mine` puts the user's file in
  the package, in place of the repo's, so it reaches their other machines at the next sync. `skip` leaves them, and the machine out of sync.
  The answer is for all conflicts at once. When they need different ones, the user can answer each in the interface. To show a conflict
  first, `andre diff <path>` gives the difference; it changes nothing.
- **`andre keep`**: the repo changes for every machine. Show the user the difference first, with `andre diff <path>`. `andre status` names
  such files as `changed`.
- **`andre move`**: when a profile lists either package: other machines get or lose the files. Say which.
- **`andre fix`**: say which change was stopped, and whether it goes on or its copies go to the trash (an import): show the `--dry-run`.
- **`andre sync`**: when they did not ask for it. It pushes to their remote.
- **`andre init`**: when this machine is not set up, or with `--force`.
- **`andre package delete`, `andre profile delete`**: always. A package's files go to andre's trash, and its links go.
- **`andre package rename`**: when a profile lists the package. On each other machine its links lead to nothing after the next sync, until
  `andre stow` runs there.
- **`andre take-out`**: always. The files leave their package for andre's trash, and the home keeps a real copy of each.
- **Any profile change** (`andre profile new`, `edit`, `rename`): always. It changes what other machines link at their next sync.

## The commands

| Command | What it does |
|---------|--------------|
| `andre status` | the profile, each package, what needs attention, git |
| `andre use <profile>` | make a profile active: links what comes, unlinks what leaves, keeps the extras |
| `andre stow` | bring the machine in line with its profile |
| `andre stow <package...>` | link packages; one outside the profile becomes an extra |
| `andre unstow <package...>` | remove links; `--copy` leaves real files |
| `andre sync [-m <message>]` | commit what changed in the repo, pull, push; `--leave-out <path>` keeps a file or folder out; a renamed file is two, the old name and the new one |
| `andre log [id]` | the changes made here, newest first; with an id, the details of one |
| `andre undo [id]` | put a change of the log back: the newest, or the one with that id |
| `andre import <path...> --to <package>` | copy files into a package and link the originals back; `--from <folder>`, `--copy-only`, `--profile` or `--extra` |
| `andre local <package>` | this machine's own file beside a shared file of the package (git, ssh, bash, zsh, tmux or ghostty); `--name` names the machine |
| `andre files [folder]` | what is in a folder: each entry's package and `state`, and what may be junk or a secret; `--all` shows what is hidden |
| `andre diff [path]` | a file of the home beside its file in the repo, as a diff; with no path, every conflict |
| `andre move <path...> --to <package>` | files to another package, with their links; `--from` names the package when more than one has them |
| `andre take-out <path...>` | files out of their package, to andre's trash; the home keeps a real copy |
| `andre fix [package]` | finish a stopped rename or move, or take the copies of a stopped import out; with several stopped, name one |
| `andre package list` | every package: its files, `state` here, why it is here and the profiles that list it |
| `andre package show <name>` | one package, and each of its files with its state |
| `andre package new <name>` | an empty package |
| `andre package rename <old> <new>` | a package: its folder, the profiles that list it and its links |
| `andre package delete <name>` | a package, to andre's trash; its links go |
| `andre profile list` | every profile of andre.yml: its includes and packages; the active one is marked |
| `andre profile show <name>` | one profile, and every package it leads to, from which profile |
| `andre profile new <name>` | a profile; `--include` and `--package` give its first includes and packages |
| `andre profile edit <name>` | its name, packages or includes; the flags are in `andre help` |
| `andre profile rename <old> <new>` | a profile; config.yml follows when it is the active one |
| `andre profile delete <name>` | a profile; its packages stay in the repo |
| `andre keep [path...]` | take files that a program replaced the link of into the repo, and link them again; no path is all of them |
| `andre init [folder]` | set this machine up: a new repo, or one there; `--clone <url>` for a remote one |

`use`, `stow`, `unstow`, `undo`, `keep`, `import`, `move`, `take-out`, `fix`, `sync` and the package and profile changes have `--dry-run`
and `--plan <id>`. `init` has `--dry-run` only: it shows what init would do, and the user decides. With `unknown` true it is a clone, and its
packages and profiles are only known after it. `andre help` lists every flag.

Paths are relative to the current folder; those of `import --from <folder>` to that folder. An import never copies over a file of the package; only `--conflicts=mine` replaces one, with a backup.


## Reading the answer

With `--json`, stdout is one object and nothing is ever asked. Each has `schema` (1), `command`, `exit` and `warnings`; `error` is there only when
something went wrong. Paths are absolute, but those in `files`, `earlier_secrets`, `submodules` and `resolve` of `sync` are as git gives them, in `repo`.

| Exit | Meaning |
|------|---------|
| 0 | done, nothing to do, or the plan was shown |
| 1 | out of sync, or conflicts that need an answer |
| 2 | an error; `error` says why |

- **status**: `in_sync`; `packages`, where `here` says why a package belongs on this machine (`""`: it does not) and `state` is the worst of its
  files; `problems`, worst first; `git`. When `changes` or `ahead` under `git` is not 0, tell the user what waits for a sync, with `last_sync` under `git` as the last one (absent: none is known), and do not sync unasked.
- **use, stow, unstow**: `plan` is the id. `steps` is what will be done. `conflicts` need an answer, one of `allowed`, before `ready` is true.
  `secret` says why the user's file may be one: `mine` then also needs `--allow-secrets`. `notes` are warnings about the plan: read them.
  `repo` is what changes in the repo itself: say it too, since other machines get it.
  No `steps`, `conflicts`, `saves` or `repo`: there is nothing to do, and `applied` stays false. Else `applied` is true when all of it was done. `done` counts the changes that were made and are still there, also after an error. `backup` is where
  replaced files went.
- **sync**: `files` will be committed, except those with `left_out`: `--leave-out` named them, or they are a `pointer`, a git repo inside this one. `push` and `pull` are commits
  as of the last fetch. A `secret` in `files` says why that file may be one. `earlier_secrets` are in commits that wait to be pushed: removing the
  file now does not help, so ask the user. `synced` is true when all of it worked. `resolve` lists the git commands after a conflict: show them to
  the user, do not run them on your own. `submodules` have to be updated by the user, with git. `kept` are files of an interrupted run.
- **package**: `packages`, each with `state` and `here` as in status, and `in`: the profiles that list it. `state` is "" for a package without files. **package show** adds `file_states`: each file's `path` in the home, its
  `source` in the repo, and its `state`.
- **profile**: `profiles`, each with its own `includes` and `packages` (in status, `packages` are all that it leads to), `active`, and `error` when it does not resolve. **profile show** adds
  `leads_to`: each package with the `from` profile it comes from, and `missing` when the repo has no such package.
- **package and profile changes**: as for use, stow and unstow.
- **move, take-out, fix**: as for use, stow and unstow. `fix` with nothing stopped says so, with exit 0.
- **files**: `files`, each with `name`, `kind` (folder, link or file), `size`, and `package` and `state` when a package has it. `junk` and
  `secret` say why an entry is junk or may be a secret: never show what is in it.
- **diff**: `files`, one for each file compared, with `path` in the home and `source` in the repo. `equal` is true when the bytes are the same.
  `diff` is the difference as diff -u writes it, the repo first; or why there is none, when the file is `binary`, very large, or there are not two files to compare. Control characters are replaced. A file that may
  be a `secret` has an empty `diff`. Exit 1 when something differs.
- **import**: `files`, each with `path`, `rel`, `verdict` (copy, already there, skip or refuse), `why` and `secret`. `new_package`, `use` (profile, extra or
  nowhere), `here`, `links`, and `copy_only` (why the originals stay as they are). `steps`, `conflicts`, `notes` and `repo` are the links and
  what follows the copies, as for stow: a package that comes to this machine is linked whole, so a conflict can be in a file you did not name.
  `plan` is the id, `ready` false when nothing is to import, or a conflict has no answer (exit 1). A refused plan (a secret, no terminal) is exit 2 with `error`.
- **local**: as for use, stow and unstow; `new_package` is this machine's package, `file` its file in the repo, which the user fills in: say where.
  `machine` is the name, from `--name` or the host name.
- **log**: `entries`, newest first, each with `id`, `summary`, `steps`, `files` and `saved`; with an id, one entry. `partial` true means the change
  is not finished: say so, and do not report it as done. `rest` true means the entry finishes a stopped change: its facts are only of that part. `files` are places in the home where a file may not be; a copy-only import may have none there.
  `unreadable` counts lines that could not be read. With an id, `undo` says whether `andre undo <id>` can put the change back: `can`, or `why` not.
- **undo**: the plan, as for use, stow and unstow; `entry` is the change that it puts back. `back` of a step, when it is there, is where a replaced link leads again;
  else `source` says it.
- **keep**: the plan, as for use, stow and unstow. Its `repo` says which files of the repo change.
- **After a sync**, look at `in_sync` only when `links_known` is true. When it is false, plan `andre stow`. When `links_error` says why that
  cannot be planned, or the plan has nothing to do, tell the user what `problems` of `andre status` says. Do not try again and again.

## Never

- Do not make, move or delete links into the repo by hand, or change files in andre's state folder (`~/.local/state/andre`).
- Do not delete a backup.
- Do not copy the content of keys, tokens or `.env` files into your answer, a commit message or a package.
