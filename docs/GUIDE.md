# Using andre

andre keeps your dotfiles in one git repo and links them into your home. Run `andre` for the full-screen interface;
every step there also has a command (`andre help`).

## The idea

- **Package**: a folder of the repo that mirrors your home. `nvim/.config/nvim/init.lua` becomes `~/.config/nvim/init.lua`.
- **Profile**: a list of packages, such as `desktop` or `server`. A profile can include others. Each machine uses one.
- **Extra**: a package that only this machine has, next to its profile.
- **Stow / unstow**: make or remove the links of a package. The links are the same as GNU Stow's, so an existing stow repo works.

Nothing changes before you have seen the plan. A file of yours that has to make room goes to
`~/.local/state/andre/backup/`, and a deleted package to `~/.local/state/andre/trash/`.

## Start

| You have | Do this |
|----------|---------|
| nothing yet | `andre`, New repo. Then open Files, mark what you want to keep, press `n` for a new package and `i` to import. The new repo has one profile, `base`, and this machine uses it |
| an old, messy repo | the same; in Files press `f` and choose the old repo. It is only read, never changed |
| a repo on another machine | `andre`, Clone; or `andre init --clone <url> --profile <name>` |
| a stow repo on this disk | `andre`, Open; or `andre init <folder>` |

## The tabs

| Tab | What for |
|-----|----------|
| Machine | what this machine uses, what needs you, and Sync |
| Packages | every package: new, rename, delete, stow, unstow |
| Profiles | which packages go together, and which profile this machine uses |
| Files | bring files from your home or an old repo into a package, move them, take them out |

`h` on Machine, or `andre log`, lists what andre changed here, and when; Undo below takes it back. `?` shows the keys of the screen you are on. Everything works with the mouse too. `t` changes the theme.

## Each day

- Edit your files as always: they are links into the repo.
- `y` on Machine, or `andre sync`, commits what changed, pulls and pushes. It never forces a push and never commits what
  looks like a secret without asking.
- On the other machine, sync, and let andre link what is new.
- Some programs save by putting a new file in place of the link. Machine and `andre status` then say "changed": enter, or `andre keep`, takes
  the new version into the repo and links it again. The review shows both versions, and the old ones go to the backup.
- If both machines changed the same lines, nothing is pushed and nothing is lost: andre shows the git commands that resolve it.

- Machine and `andre status` say when changes wait for a sync, and how long ago the last one was. andre never syncs by itself.

## One machine that differs

- `andre local git` gives this machine a file of its own: `~/.gitconfig` includes `~/.gitconfig.local`, which is in the repo as the package
  `git-<machine>`. Put there what only this machine needs. It works for git, ssh, bash, zsh, tmux and ghostty; machines without the file are fine.
  A `.bashrc` or `.zshrc` that ends early, with `return` or `exec`, never comes to the include: move it up.
- The package goes into the active profile, so give a machine a profile of its own first when it shares one: `andre profile new`.

## Undo

- `andre undo` puts the newest change back, `andre undo <id>` the one with that id in `andre log`. In the interface: `h` on Machine, then enter
  on the change. You see the plan first, as for any change, and an undo is in the log too.
- The newest goes first: a change cannot be undone while a later one of the same package, profile or file stands on it. andre names that one.
- A sync, an init and an undo cannot be undone, nor can a move that also changed links of other files. A sync is in git: use `git revert`.
- A deleted package comes back from the trash, and a replaced file from the backup. When you deleted those, andre says so and changes nothing.

## Commands, scripts and agents

- `andre package` and `andre profile` list, show and change what the Packages and Profiles tabs do: `andre help` has them all.
- `andre files`, `import`, `move` and `take-out` do what the Files tab does. `andre diff` shows how a file differs from the one in the repo, and
  `andre fix` ends a change that was stopped halfway.
- `--dry-run` shows what `use`, `stow`, `unstow`, `undo`, `sync`, `import`, `move`, or a package or profile change would do, and a plan id. `--plan <id>` then does exactly that, without a
  question, and refuses when anything changed in between.
- `--json` gives one object, for scripts. The exit code is 0 when all is well, 1 when the links need something, 2 for an error.
- `andre skill` prints a guide for an AI agent, and `andre skill install` adds it to `~/.claude/skills`. Then you can ask your agent to
  change your dotfiles while you watch in the interface.

## Two variants of one app

Make two packages, such as `starship` and `starship-lite`, and put each in the profiles that want it. andre refuses a
profile that holds both, because they have the same file.

## The two files

`andre.yml` is in the repo, for all machines:

```yaml
packages: .                      # the folder that holds the packages
ignore: [.DS_Store, "*.swp"]
profiles:
  base:    { packages: [bash, git] }
  desktop: { includes: [base], packages: [ghostty, starship] }
  server:  { includes: [base], packages: [starship-lite] }
```

`~/.config/andre/config.yml` is this machine's own, and stays out of the repo:

```yaml
repo: ~/dotfiles
profile: desktop
extras: [btop]
theme: catppuccin-macchiato
icons: unicode                   # or nerd
```

andre keeps your comments in both.

## Limits

- Submodules and git repos inside the repo are not synced. andre says so.
- A pull that has to replay your commits runs only your commit-message hooks.
- If a program saves a file in the very moment a pull writes the same file, that save can be lost. This takes milliseconds,
  longer with slow git filters such as git-lfs.
