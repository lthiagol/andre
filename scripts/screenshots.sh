#!/usr/bin/env bash
# Takes the pictures of docs/screenshots with VHS, in the mocked world. Run it as `make screenshots`.
set -euo pipefail
cd "$(dirname "$0")/.."
command -v vhs >/dev/null || { echo "vhs is not installed: brew install vhs" >&2; exit 1; }
# This font has every icon of the interface; many others leave blanks.
font="DejaVu Sans Mono"
fonts=("${XDG_DATA_HOME:-$HOME/.local/share}/fonts" "$HOME/Library/Fonts" /Library/Fonts /usr/share/fonts)
[[ -n $(find -L "${fonts[@]}" -name DejaVuSansMono.ttf -print -quit 2>/dev/null) ]] ||
  { echo "the font $font is not installed: https://dejavu-fonts.github.io" >&2; exit 1; }
out=docs/screenshots
mkdir -p "$out"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
go build -ldflags '-X main.version=v2' -o "$bin/andre" ./cmd/andre
go build -o "$bin/world" ./e2e/world/cmd/world

# shoot <scenario> <command> <picture or tape line>...: a name ending in .png takes a picture.
# Each one has a world of its own, so they can run side by side.
shoot() {
  local scenario=$1 command=$2 step dir=$bin/$1
  shift 2
  mkdir "$dir"
  {
    printf 'Output "%s/out.gif"\nSet Shell bash\nSet FontFamily "%s"\nSet FontSize 14\nSet Width 1300\nSet Height 760\nSet Padding 0\n' "$dir" "$font"
    printf 'Hide\nType "clear; %s/world -dir %s/world -bin %s -scenario %s %s"\nEnter\nSleep 4s\nShow\n' "$bin" "$dir" "$bin" "$scenario" "$command"
    for step in "$@"; do
      case $step in
        *.png) printf 'Sleep 600ms\nScreenshot "%s/%s"\nSleep 200ms\n' "$out" "$step" ;;
        *) printf '%s\nSleep 500ms\n' "$step" ;;
      esac
    done
  } > "$dir/demo.tape"
  vhs "$dir/demo.tape" > "$dir/log" 2>&1 || { tail -5 "$dir/log" >&2; return 1; }
}

# Some changes first, so that History has something to show.
cat > "$bin/changes" <<'SH'
#!/bin/sh
{
  andre use server --yes
  andre use workbench --yes
  andre import ~/.inputrc --to readline --profile --yes
  andre local git --name tower --yes
  andre undo --yes
} > /dev/null 2>&1
exec andre
SH
chmod +x "$bin/changes"

pids=()
shoot conflict andre machine.png Enter review.png Escape 'Type "2"' 'Down 3' packages.png 'Type "3"' 'Down 2' profiles.png & pids+=($!)
shoot empty andre Enter 'Sleep 1s' Escape 'Type "4"' 'Down 2' Space 'Down 2' Space 'Type "n"' Ctrl+U 'Type "bash"' Enter 'Sleep 6s' files.png & pids+=($!)
shoot synced "$bin/changes" 'Type "h"' 'Down 2' history.png & pids+=($!)
for pid in "${pids[@]}"; do wait "$pid"; done
ls "$out"
