# AGENTS.md - andre

Rust TUI (ratatui) for managing dotfiles on the GNU Stow model.
Two crates: `andre-core` (logic, no TUI deps) and `andre` (TUI binary).

## Build and test

- `make test`: fmt-check, deps/docs checks, clippy -D warnings, all test tiers. Must pass before you call work done.
- `make ci`: what CI runs. `make test-unit` gives a fast loop.
- E2E tiers and `make coverage-check` need GNU `stow` on `PATH`. Coverage floors live in `scripts/coverage-check.py`. To re-baseline one, record the measured % and the reason in `CHANGELOG.md`.
- Evidence is the command you ran and its exit code, not a description.

## Git

- Work on `wip`. `stable` is fast-forwarded from `wip` when CI is green.
- Every code change needs a `CHANGELOG.md` entry under `Unreleased` (CI checks this). Version bumps happen at promotion.
- Open work lives in `todo.txt`. Add one imperative line when you find work, and delete it when the work lands. Update `ROADMAP.md` by hand when the version, branch state or direction changes.

## Design rules (not machine-checked)

- Keep state, runtime and render separate. Viewport and scroll bookkeeping goes in `prepare`/`update`, never in `render`.
- App-wide feedback such as toasts belongs on `AppContext`, not on one screen.
- Modal popups are `Option<State>` fields on the component, and `handle_key` checks them first. Override `input_mode()` when a popup or text input should block global keys.
- Resolve config paths only through `andre_core::path::resolve_path`.
- Use stock ratatui widgets for generic UI. Domain widgets (file browser, group list) stay custom.
- Prefer `std` + `andre-core` over a new crate. A new dependency needs a `# reason` comment in `Cargo.toml` (checked). Bump `ratatui` deliberately.
- Tests: use `make_test_app()` / `App::with_home` so tests never touch the real `$HOME`. Drive the app with `push_component` + `component_dispatch`, and inspect state via `as_any().downcast_ref()`.
