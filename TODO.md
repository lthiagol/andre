# Todo

Planned work only. When an item is finished, the same commit removes it here and adds it to `CHANGELOG.md` under Unreleased.
An item is finished when its end-to-end tests pass and it was tried by hand: see [`docs/SMOKE.md`](docs/SMOKE.md).

## Later

- [ ] In the interface, an import of a folder searches only the first 256 KB of each file for secrets; the command searches all of it.
- [ ] Undo of a move that also changed links of other files. Now andre refuses it, and says so.
- [ ] The interface cannot stop a long apply; the commands can, with ctrl+c (`App.Stop`).
- [ ] Some messages in the interface name a shell command where a key would do (`internal/app`: `actions.go`, `app.go`, `problems.go`).
- [ ] The tests of `internal/ui` take about a minute, most of it in `TestEveryKeyDoesSomething`.
- [ ] Sync when `andre.yml` cannot be read, so that a repair can be pulled. Now andre names the git command.
- [ ] Git hooks set in the config (`hook.<name>.command`, newer git) would also run while a pull replays commits.
- [ ] The notes of an interrupted run are dropped when the home is an empty mount point; wait for the disk instead.
- [ ] Look for keys and tokens in UTF-16 text too.
- [ ] A dead link of a package that is gone from the repo is not named or removed when an unwanted package has the same path, such as
      `starship.toml` with starship gone and starship-lite in the repo.
- [ ] A listed package that is in the repo under another name, or as a link: the screens say "skipped" while use and stow refuse, and the
      advice does not fit an extra or a link that leads out of the repo. Work it out once, in `internal/app`.
