#!/usr/bin/env bash
# 25 — keys after opening Logix views: opening a second (third) routine view
# must leave the keyboard with VS Code, so Ctrl+Shift+P and F1 open the
# command palette without a click first. Without `window.focus()` at the
# webview's mount, focus stayed on the webview's outer frame from the second
# opened view on and every chord was dropped.
set -uo pipefail
CHECK=25-logix-view-keys
source "$HOME/smoke/lib.sh"
export G_PACE=fast
source "$HOME/fixtures/gestures.sh"
rm -rf "$PROFILE"
ext_scaffold my-plant
cp "$HOME/fixtures/viewgaps.L5X" "$PROJ/"
smoke_open "$PROJ" viewgaps.L5X
key Escape; hide_sidebar; sleep 3
palette_up() { [[ $(pg '[...document.querySelectorAll(".quick-input-widget")].filter(e=>getComputedStyle(e).display!=="none").length') -ge 1 ]]; }
for r in FlowLogic MainRoutine Blank; do
  vs_cmd "nautilus: Open Logix Routine…" 3; xdotool type --delay 60 "$r"; sleep 1.5; xdotool key Return; sleep 4
  for chord in ctrl+shift+p F1; do
    xdotool key --clearmodifiers "$chord"; sleep 2
    png=$(shot "$r-$chord")
    if palette_up; then pass "$r: $chord opens the palette right after the view opens" "$png"
    else fail "$r: $chord did nothing right after the view opened (focus is stuck in the webview)" "$png"; fi
    xdotool key --clearmodifiers Escape; sleep 0.6
  done
done

# The previews that open BESIDE a text file (preserveFocus) must NOT take the
# keyboard: typing after opening one lands in the text file.
vs_cmd "View: Close All Editors" 1
open_file program.fbd 3
vs_cmd "nautilus: Open FBD Diagram Preview" 6
xdotool type --delay 60 "zzqmark"; sleep 1; key ctrl+s; sleep 1.5
png=$(shot beside-typing)
if grep -q zzqmark "$PROJ/program.fbd"; then pass "FBD preview opened beside program.fbd: typing still lands in the text file" "$png"
else fail "FBD preview opened beside program.fbd took the keyboard: typed text did not reach the file" "$png"; fi
