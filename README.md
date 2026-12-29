# A.N.D.R.E.

*Another Neat Dotfile Repository Engine*: a terminal app that keeps your dotfiles in one git repo, links them into your
home on each machine, and keeps them in sync.

![The Machine tab: what this machine uses and what needs you](docs/screenshots/machine.png)

- **See it first.** Every change to your links and packages shows its plan before anything happens, and a file that has to make room is backed up.
- **Profiles.** Say which packages go together, and give each machine the profile it needs.
- **Bring files in.** Pick files from your home, or from an old repo, and turn them into packages.
- **Sync.** Commit, pull and push in one step. It never forces a push, and asks before it commits what looks like a secret.
- **History and undo.** See what andre changed on this machine, and take most changes back.
- **Works with GNU Stow repos.** The links are the same, and Stow itself is not needed.
- **Keys, mouse or commands.** The commands have `--dry-run` and `--json`, for scripts and AI agents.

andre is tested on Linux and macOS in made-up homes, and is still new on real ones.

## Install

**Homebrew**, on macOS or Linux:

```sh
brew tap lthiagol/tap
brew trust lthiagol/tap        # Homebrew 7 or later
brew install lthiagol/tap/andre
```

**From source**, with Go 1.26 or later, git and make:

```sh
git clone https://github.com/lthiagol/andre.git
cd andre
make install                   # into ~/bin; BINDIR=/some/dir for another place
```

The folder has to be in your `PATH`. `make uninstall` removes it, and `make help` lists the other targets.

## Try it safely

From a clone, andre can run in a made-up home, away from your real one:

```sh
make demo                      # a machine with a dotfiles repo
make demo SCENARIO=empty       # a new machine, to build a repo from its files
make demo SCENARIO=conflict    # files in the way
```

## Start

Run `andre` and choose: a new repo, a clone of the one you have, or a stow folder on this disk. Or use the commands:

```sh
andre init --clone <url> --profile <name>   # set this machine up
andre status                                # what is linked, and what is not
andre sync                                  # commit, pull and push
andre undo                                  # take the last change back
```

`andre help` lists them all, and `?` shows the keys of the screen you are on.

## Screens

| | |
|---|---|
| **Review**: the plan, and both versions of a file ![Review](docs/screenshots/review.png) | **Packages**: each app's files and their state ![Packages](docs/screenshots/packages.png) |
| **Profiles**: which packages go together ![Profiles](docs/screenshots/profiles.png) | **Files**: bring files into a package ![Files](docs/screenshots/files.png) |
| **History**: what changed here, and undo ![History](docs/screenshots/history.png) | |

## More

- [User guide](docs/GUIDE.md)
- [Changelog](CHANGELOG.md) and [roadmap](ROADMAP.md)
- [Design](docs/design/GO.md)

## License

[MIT](LICENSE)
