# gestures.sh — the rig's verbs: drive the nautilus VS Code extension's
# GRAPHICAL editors (SFC, Ladder, FBD, Mimic, Component ports) and the
# workbench's own dialogs the way a person does: pointer and keyboard, through
# xdotool, on the rig's window. SOURCED inside the container, after prep.sh
# (which sources lib.sh and puts the CDP `code` wrapper on PATH); every entry
# point pushes tools/rig/verbs/ in as ~/fixtures:
#
#     source "$HOME/fixtures/prep.sh"
#     source "$HOME/fixtures/gestures.sh"
#
# HOW A VERB FINDS ITS TARGET. Semantic arguments ("step Fill", "rung
# pump_run", "pin IN1 of block w1", "equipment P101 port out") are resolved to
# window pixels at the moment of the gesture by asking the webview's DOM where
# that element is (cdp.js, beside this file, over VS Code's DevTools port —
# READ-ONLY: getBoundingClientRect, never a synthetic event). Every click,
# drag and keystroke is still xdotool on the real window, so what a take
# records is what a person would do. Nothing here assumes a window size, a zoom level or
# a layout: a chart that grew three steps since the last beat still resolves.
#
# The few pixel constants left are named where they are used, with the frame
# they were measured at.
#
# Every verb is SAVE-then-READ: it waits for the edit to round-trip (the
# diagram re-renders from the text), saves, and greps the file. On a miss it
# returns non-zero with a one-line reason on stderr; `g_try` in a self-test
# turns that into a FAIL line instead of a dead beat.
#
# THE VERBS (each returns 0 only once the saved file shows the edit):
#   ed_open_diagram <file>                    diagram EDITOR, one editor group
#   diagram_zoom in|out|fit [n]               Ctrl+= / Ctrl+- / Ctrl+0
#   SFC   sfc_init · sfc_add_step <after|-> <name>
#         sfc_add_transition <from> <to> [cond]          (adds <to> if new)
#         sfc_add_transition_condition <From->To> <cond>
#         sfc_add_action <step> <qualifier> <target> [time]
#         sfc_add_alt_branch <from> <to> [cond] · sfc_add_parallel_branch <From->To> <step>
#         sfc_rename_step <old> <new>
#   LD    ld_add_rung [name] · ld_add_contact <rung> <tag> [nc]
#         ld_add_coil <rung> <tag> [set|reset] · ld_add_block <rung> <TYPE> [inst] [args]
#         ld_rename_block <rung> <old> <new> · ld_declare <name> [VAR_EXTERNAL|VAR]
#         ld_add_branch <rung> <around-tag> [leg-tag]
#         ld_or_select <rung> <tag> <tag> [tag…]   (Ctrl-click, O: one N-leg OR)
#         ld_branch_or_leg <rung> [path]           (click the branch's rails, O: + leg)
#         ld_move_element <rung> <element> <target-rung> [before-element]   (drag)
#   FBD   fbd_add_block <FN|FB TYPE> <name> [inputs|args] [x y] · fbd_zoom_to <node> [notches]
#         fbd_add_block_at <FN> <name> <x y|auto> [inputs]   (double-click canvas → palette → there)
#         fbd_open_zoom [min] · fbd_fit_all [max]   (the readable opening frame; Ctrl+0 still fits)
#         fbd_wire <node.PIN> <node.PIN> · fbd_add_tag_ref <tag> [node.PIN]
#         fbd_add_comment <text> · fbd_move_node <node> <dx> <dy>   (drag; pins it)
#         fbd_add_function <FN> <name> [inputs]   (block → wire, any FUNCTION name)
#         fbd_add_coil <tag> <source> · fbd_declare <name> <type> [VAR_EXTERNAL|VAR]
#         fbd_disconnect <node.PIN>               (select the wire, Delete)
#   Mimic mimic_drop <Component> <x> <y> [id] · mimic_bind <id> <prop> <tag>
#         mimic_pipe <id.port> <id.port>  (mimic_pipe_direct: the documented
#         gesture, broken in 0.11.1 — see the content repo's
#         ex01-lift-station/GESTURE-FINDINGS.md)
#   Ports component_edit_ports <Component> · component_add_port <name>
#         component_set_port_dir <name> <dir|auto>
#         component_move_port <name> <dx> <dy>   (drag the dot)
#         (all in the component preview pane, beside the mimic)
#   assert_file_contains <file> <ERE>         save, then grep
#   LD+   ld_select_node · ld_add_contact_after · ld_wrap_branch · ld_add_leg
#         ld_toggle_nc · ld_retag_fb_args · ld_edit_fb_args · ld_retag_placeholder
#         ld_delete_node · ld_add_contact_c · ld_add_coil_c · ld_op_trunc
#   Mimic+ mimic_bind_at <id> <fx> <fy> <prop> <tag>
#   Page  page_el_box · page_click_button · page_text · dialog_up
#         (the WORKBENCH page: custom dialogs, notification toasts)
#   API   api_get · api_post (the controller at $PORT) · px_count (a frame)
# The LD+/Mimic+/Page/API verbs were gestures-c.sh and beats-lib-b.sh in the
# content repo (ex01-lift-station's build beats); they are folded in here,
# below the editors they drive, and are not all in selftest.sh yet.
# Lower-level: cdp/js/el_box/el_at/el_settled, click_el/dclick_el, g_drag_to,
# float_edit, wait_js. No verb assumes a window size; the rig's (prep.sh:
# 1600x1000, zoomLevel 2.5) is simply what they were proven at.
#
# PACE. G_PACE=human (default) moves the pointer with lib.sh's human_move —
# what a take wants. G_PACE=fast teleports (rehearsals, the self-test's
# re-runs). Either way there are settles after each gesture for the round
# trip through `naut <lang> edit`.

G_PACE=${G_PACE:-human}
# cdp.js sits beside this file (tools/rig/verbs/, pushed in as ~/fixtures).
G_RIG=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

# ── plumbing ────────────────────────────────────────────────────────────────

g_err() { printf '  \033[31mgesture:\033[0m %s\n' "$*" >&2; return 1; }

# _g_frame — the CSD shadow margins (launch_vscode grabs inside them; xdotool
# --window coordinates include them). cdp.js adds them to every box.
_g_frame() {
  local ext l r t b
  ext=$(xprop -id "$WIN" _GTK_FRAME_EXTENTS 2>/dev/null | grep -oE '[0-9]+(, [0-9]+){3}') || true
  [[ -n $ext ]] || { echo "0 0"; return; }
  IFS=', ' read -r l r t b <<<"$ext"
  echo "$l $t"
}

# cdp <cmd> <js> — see cdp.js. `doc` is the ACTIVE webview's document.
cdp() {
  local fl ft
  read -r fl ft <<<"$(_g_frame)"
  FRAME_L=$fl FRAME_T=$ft ELECTRON_RUN_AS_NODE=1 /usr/share/code/code "$G_RIG/cdp.js" "$@"
}
# js <expr> — evaluate in the active webview, print the JSON result.
js() { cdp eval "$1"; }
# js_true <boolean expr> — status only.
js_true() { [[ $(cdp eval "!!($1)" 2>/dev/null) == true ]]; }

# el_box <js → Element> — "x y w h" in window coordinates; fails if absent.
el_box() { cdp rect "$1" 2>/dev/null; }
# g_reveal <js → Element> — bring the element into view and out from under
# anything drawn over it, the way a person would: Ladder and SFC scroll on a
# plain wheel (up/down), and the zoom controls sit on their bottom-left, so
# a covered or off-screen target is wheeled clear. Off to a SIDE (a zoomed
# ladder) or anywhere off-screen in FBD (whose wheel ZOOMS, and whose empty-
# canvas drag pans — a drag that starts on a node moves it instead) gets the
# editor's own fit button, once: a fitted view shows everything.
g_reveal() {
  local b x y w h v i vx vy fitted= prev=
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14; do
    b=$(el_box "$1") || return 1
    read -r x y w h v <<<"$b"
    [[ ${v:-1} == 1 ]] && return 0
    # wheeling no longer moves it (the pane is at the end of its scroll and
    # the zoom controls still cover it): treat like off-to-a-side
    [[ "$x $y" == "$prev" ]] && v=3
    prev="$x $y"
    if js_true 'doc.querySelector(".svelte-flow")'; then
      [[ -n $fitted ]] && break
      _g_fit_button 'doc.querySelector(".svelte-flow__controls-fitview")' || break
      fitted=1; continue
    fi
    # mimic / component: the canvas is scaled to fit — nothing to scroll to
    js_true 'doc.querySelector(".canvas > .eq, .stage, aside button.item")' && return 0
    if [[ $v == 3 ]]; then
      [[ -n $fitted ]] && break
      _g_fit_button 'doc.querySelector(".zctl button[aria-label=\"fit view\"]")' || break
      fitted=1; continue
    fi
    read -r vx vy <<<"$(cdp vp)"
    xdotool mousemove --window "$WIN" "$vx" "$vy"; sleep 0.2
    case $v in
      -1) xdotool click 4 ;;
      2)  xdotool click 5 ;;
      0)  if (( y > vy )); then xdotool click 5; else xdotool click 4; fi ;;
    esac
    sleep 0.5
  done
  g_err "could not bring ${1:0:60}… into view"
}
# _g_fit_button <js → button> — click a fit-view button (no reveal: it is
# always on screen) and let the view settle.
_g_fit_button() {
  local b x y w h v
  b=$(el_box "$1") || return 1
  read -r x y w h v <<<"$b"
  g_click $((x + w / 2)) $((y + h / 2)) 1.2
}

# el_at <js → Element> [fx] [fy] — a point inside the element's box at
# fraction fx,fy (default the centre): "x y". Scrolls it into view first.
el_at() {
  local b x y w h v
  g_reveal "$1" || true
  b=$(el_box "$1") || return 1
  read -r x y w h v <<<"$b"
  awk -v x="$x" -v y="$y" -v w="$w" -v h="$h" -v fx="${2:-0.5}" -v fy="${3:-0.5}" \
    'BEGIN{printf "%d %d\n", x + w*fx, y + h*fy}'
}

# wait_js <boolean expr> [seconds] — poll the webview until it holds.
wait_js() {
  local limit=${2:-10} i
  for ((i = 0; i < limit * 4; i++)); do js_true "$1" && return 0; sleep 0.25; done
  return 1
}

# g_move <x> <y> — pointer to a window point, at the take's pace.
g_move() {
  if [[ $G_PACE == human ]]; then human_move "$1" "$2" 30 0.6
  else xdotool mousemove --window "$WIN" "$1" "$2"; fi
  sleep 0.2
}
g_click() { g_move "$1" "$2"; xdotool click 1; sleep "${3:-0.6}"; }
g_dclick() { g_move "$1" "$2"; xdotool click --repeat 2 --delay 90 1; sleep "${3:-0.8}"; }
# click_el / dclick_el <js → Element> [fx fy] — aim at an element, click.
click_el() { local p; p=$(el_at "$1" "${2:-0.5}" "${3:-0.5}") || { g_err "not on screen: ${1:0:90}…"; return 1; }; g_click $p; }
dclick_el() { local p; p=$(el_at "$1" "${2:-0.5}" "${3:-0.5}") || { g_err "not on screen: ${1:0:90}…"; return 1; }; g_dclick $p; }
# g_drag <x1> <y1> <x2> <y2> — press, carry, release (human_drag at human
# pace; a stepped drag otherwise — a teleport between press and release is
# not a drag to pointer-event code).
g_drag() {
  if [[ $G_PACE == human ]]; then human_drag "$@"; sleep 0.6; return; fi
  local i
  xdotool mousemove --window "$WIN" "$1" "$2"; sleep 0.2; xdotool mousedown 1; sleep 0.2
  for i in 1 2 3 4 5 6 7 8 9 10; do
    xdotool mousemove --window "$WIN" $(($1 + ($3 - $1) * i / 10)) $(($2 + ($4 - $2) * i / 10)); sleep 0.04
  done
  sleep 0.2; xdotool mouseup 1; sleep 0.6
}
# el_settled <js → Element> [fx fy] — el_at, once the element has stopped
# moving (two reads 0.4 s apart agree): the FBD re-lays out a network after
# an insert, and a pin measured mid-shuffle is a pin on the wrong block.
el_settled() {
  local a b i
  a=$(el_at "$@") || return 1
  for i in 1 2 3 4 5 6 7 8 9 10; do
    sleep 0.4; b=$(el_at "$@") || return 1
    [[ $a == "$b" ]] && { echo "$b"; return 0; }
    a=$b
  done
  echo "$b"
}
# g_drag_to <x1> <y1> <js → target Element> — press at x1,y1, carry to the
# target, RE-AIM at the target's current centre before letting go (a drag
# that starts a relayout would otherwise drop where the target used to be).
g_drag_to() {
  local x1=$1 y1=$2 t=$3 p
  p=$(el_settled "$t") || { g_err "no drop target"; return 1; }
  if [[ $G_PACE == human ]]; then human_move "$x1" "$y1" 40 0.8; sleep 0.5
  else xdotool mousemove --window "$WIN" "$x1" "$y1"; sleep 0.2; fi
  xdotool mousedown 1; sleep 0.35
  if [[ $G_PACE == human ]]; then human_move $p 55 1.2
  else local i x2 y2; read -r x2 y2 <<<"$p"; for i in 1 2 3 4 5 6 7 8 9 10; do xdotool mousemove --window "$WIN" $((x1 + (x2 - x1) * i / 10)) $((y1 + (y2 - y1) * i / 10)); sleep 0.04; done; fi
  sleep 0.3
  p=$(el_at "$t") && xdotool mousemove --window "$WIN" $p
  sleep 0.3; xdotool mouseup 1; sleep 0.8
}

# g_type <text> — into whatever has focus, at a readable speed.
# _g_focus — keys go to the X-focused window, and the rig's window can lose
# focus (a dimmed title bar; seen after a quick-open): re-activate it first.
_g_focus() { [[ $(xdotool getactivewindow 2>/dev/null) == "$WIN" ]] || { xdotool windowactivate --sync "$WIN" 2>/dev/null; sleep 0.3; }; }
g_type() { _g_focus; xdotool type --delay "${G_TYPE_DELAY:-45}" -- "$1"; sleep 0.3; }
g_key() { _g_focus; xdotool key --clearmodifiers "$@"; sleep 0.4; }

# button_el <label> — a <button> whose text is exactly <label> (trimmed).
button_el() { printf '[...doc.querySelectorAll("button")].find(b => b.textContent.trim() === %s && b.offsetParent !== null)' "$(_q "$1")"; }
# _q <s> — a JS string literal.
_q() { python3 -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$1"; }
click_button() { click_el "$(button_el "$1")" || g_err "no visible button '$1'"; }

# float_edit <text> — the in-place editor a double-click opens
# (FloatEditor.svelte): select what is there, type over it, Enter. Waits for
# the field to exist and hold focus first — typing into nothing would land
# the keystrokes on the canvas as shortcuts (N, M, B, Del…).
float_edit() {
  wait_js 'doc.activeElement && /^(INPUT|TEXTAREA)$/.test(doc.activeElement.tagName)' 5 \
    || { g_err "no in-place editor took focus"; return 1; }
  g_key ctrl+a
  g_type "$1"
  g_key Return
  sleep 0.8
}

# ── files ───────────────────────────────────────────────────────────────────

# g_save — Ctrl+S with focus in the diagram (every diagram editor forwards
# it to the document), then a beat for the write.
g_save() { g_key ctrl+s; sleep 1.2; }

# assert_file_contains <file> <regex> — save, then grep -E the file. The
# lib.sh assert_buffer_clean idea (save FIRST, then read disk), but with a
# return code instead of a die, so a self-test can go on to the next verb.
assert_file_contains() {
  local f=$1 re=$2
  [[ $f == /* ]] || f=$PROJ/$f
  g_save
  grep -Eq -- "$re" "$f" || { g_err "$(basename "$f") has no /$re/"; return 1; }
}

# ── opening ─────────────────────────────────────────────────────────────────

# editor_groups — how many editor groups the workbench has.
editor_groups() { cdp page 'document.querySelectorAll(".editor-group-container").length'; }

# diagram_ready — the active webview has painted its editor (any of them).
_G_READY='doc.querySelector(".svelte-flow__node, svg.rsvg, svg.chart, .palette, .canvas, .banner, .host .bar")'

# ed_open_diagram <file> — <file> (relative to $PROJ) in its diagram EDITOR,
# as the only editor group.
#
# .fbd/.ld/.sfc register their diagram editors at priority "option" (README
# trap 2), so this opens the TEXT by quick-open and then runs "Open as
# Diagram Editor", which REPLACES the tab. Everything else is closed first:
# that command fuzzy-matches the preview command when the file is already a
# diagram (README, "Webview reads assume ONE editor group"), and a second
# group halves the canvas every other verb aims into.
# *.mimic.json / *.component.json are default-priority custom editors, so
# quick-open alone gives the editor (once the extension is active — it is,
# after launch_vscode on a nautilus project).
ed_open_diagram() {
  local f=$1 base
  G_FILE=$f   # the file every verb after this saves and reads back
  base=$(basename "$f")
  vs_cmd "View: Close All Editors" 1.2
  open_file "$base" 3
  # Quick-open reopens a file with the editor it last had: a .fbd that was
  # a diagram earlier in the session comes back AS the diagram, and then
  # "Open as Diagram Editor" is not offered, the palette fuzzy-matches "Open
  # FBD Diagram Preview", and the area splits. So only ask when what opened
  # is the text (no webview on screen).
  case $f in
    *.fbd|*.ld|*.sfc|*.L5X|*.l5x)
      cdp eval 1 >/dev/null 2>&1 || vs_cmd "nautilus: Open as Diagram Editor" 4 ;;
  esac
  wait_js "$_G_READY" 20 || { g_err "$base: no diagram painted"; return 1; }
  local n; n=$(editor_groups)
  [[ $n == 1 ]] || { g_err "$base: $n editor groups, want 1"; return 1; }
  [[ $(xdotool getwindowname "$WIN") == *"$base"* ]] || { g_err "$base: title is $(xdotool getwindowname "$WIN")"; return 1; }
  sleep 1
}

# ── view ────────────────────────────────────────────────────────────────────

# diagram_zoom <in|out|fit> [times] — Ladder / SFC / FBD zoom by keyboard
# (Ctrl+= / Ctrl+- / Ctrl+0, which the diagrams keep to themselves). Focus
# must be in the diagram: click an empty spot of it first.
diagram_zoom() {
  local k n=${2:-1} i
  case $1 in in) k=ctrl+equal ;; out) k=ctrl+minus ;; fit) k=ctrl+0; n=1 ;; *) g_err "diagram_zoom in|out|fit"; return 1 ;; esac
  local pct='[...doc.querySelectorAll("div, span, button")].find(e => !e.children.length && /^\d+%$/.test(e.textContent.trim()))?.textContent.trim() ?? ""'
  local before after
  # focus the zoom pane (tabindex -1: a click on its empty area focuses it)
  js_true 'doc.querySelector(".zpane .flow")' && click_el 'doc.querySelector(".zpane .flow")' 0.6 0.5
  before=$(js "$pct")
  for ((i = 0; i < n; i++)); do g_key "$k"; sleep 0.3; done
  sleep 0.8
  after=$(js "$pct")
  # Ladder/SFC show a % readout; FBD has none (nothing to compare)
  [[ $before == '""' || $before != "$after" || $1 == fit ]] || { g_err "zoom readout stayed $before"; return 1; }
}

# fbd_zoom_to <node> [notches, default 3] — wheel-zoom the FBD about a node
# (xyflow zooms toward the pointer): closer than the opening frame, which
# is at least READABLE_ZOOM (0.9, #79) — still small for a take's close-up.
fbd_zoom_to() {
  local p i
  p=$(el_settled "$(fbd_node_el "$1")") || { g_err "no FBD node $1"; return 1; }
  g_move $p
  for ((i = 0; i < ${2:-3}; i++)); do xdotool click 4; sleep 0.35; done
  sleep 0.8
}

# ── SFC ─────────────────────────────────────────────────────────────────────
# SfcView.svelte: steps are <g class="step"> with <text class="stepname">;
# transitions are <g class="trans"> with a <rect class="barhit"> (or, for a
# loop back, a compact <g class="jump">) and a <text class="cond">. A
# transition has no name on the chart unless the text gives it one, so the
# verbs name it by its ends, "From->To", and find it by geometry: the bar
# between From's box and To's box, over To's column (a loop back is the ↩
# chip whose title says "jumps to To"). Newer builds carry each transition's
# ends as data-from/data-to, which sfc_trans_el prefers.

sfc_step_el() { printf '[...doc.querySelectorAll("svg.chart g.step")].find(g => g.querySelector("text.stepname")?.textContent.trim() === %s)' "$(_q "$1")"; }

# sfc_trans_el <From->To> [part] — part: "hit" (the click target, default)
# or "cond" (the condition text, for a double-click).
sfc_trans_el() {
  local from=${1%%->*} to=${1##*->} part=${2:-hit}
  cat <<JS
(() => {
  const step = (n) => [...doc.querySelectorAll("svg.chart g.step")].find(g => g.querySelector("text.stepname")?.textContent.trim() === n);
  const A = step($(_q "$from"))?.querySelector("rect.box").getBoundingClientRect();
  const Bg = step($(_q "$to")); const B = Bg?.querySelector("rect.box").getBoundingClientRect();
  if (!A || !B) return null;
  const bcx = B.left + B.width / 2, acx = A.left + A.width / 2;
  const part = (t) => "$part" === "cond" ? t.querySelector("text.cond") : (t.querySelector("rect.barhit") || t.querySelector("rect.jumpbox"));
  // By its ends first (data-from/data-to, on builds that carry them): FROM holds
  // From and TO holds To — the plain From -> To one before a join or a
  // divergence that merely includes them. Geometry is the fallback.
  const ends = (t, k) => (t.dataset[k] ?? "").split(",").filter(Boolean);
  const byEnds = [...doc.querySelectorAll("svg.chart g.trans[data-from]")]
    .filter(t => ends(t, "from").includes($(_q "$from")) && ends(t, "to").includes($(_q "$to")))
    .sort((x, y) => (ends(x, "from").length + ends(x, "to").length) - (ends(y, "from").length + ends(y, "to").length));
  if (byEnds.length) return part(byEnds[0]);
  let best = null, bd = 1e9;
  for (const t of doc.querySelectorAll("svg.chart g.trans")) {
    const j = t.querySelector("g.jump");
    let r, d;
    if (j) {
      if (!(j.querySelector("title")?.textContent || "").includes("jumps to " + $(_q "$to"))) continue;
      r = j.querySelector("rect.jumpbox").getBoundingClientRect();
      // the ↩ chip hangs just under its SOURCE step
      if (r.top < A.bottom - 4 || r.top > A.bottom + A.height || Math.abs(r.left + r.width / 2 - acx) > A.width / 2) continue;
      d = r.top - A.bottom;
    } else {
      const h = t.querySelector("rect.barhit"); if (!h) continue;
      r = h.getBoundingClientRect();
      const cy = r.top + r.height / 2;
      if (cy < A.bottom - 4 || cy > B.top + 4) continue;
      if (!(r.left <= bcx && r.right >= bcx)) continue;
      d = cy - A.bottom;
    }
    if (d < bd) { bd = d; best = t; }
  }
  if (!best) return null;
  return part(best);
})()
JS
}

# sfc_wait_model <js boolean> — the chart re-rendered to include the edit.
sfc_wait() { wait_js "$1" "${2:-10}" || { g_err "the chart never showed the edit (${G_WHAT:-?})"; return 1; }; }

# sfc_select_step <name> — click the step's box (upper third: the ⊙
# connect handle sits on the bottom edge, and a press there starts a
# connect drag instead of selecting).
sfc_select_step() {
  click_el "$(sfc_step_el "$1") && $(sfc_step_el "$1").querySelector('rect.box')" 0.5 0.3 \
    || { g_err "no step $1"; return 1; }
  wait_js "$(sfc_step_el "$1").classList.contains('selected')" 3 || { g_err "step $1 did not select"; return 1; }
}
sfc_select_trans() {
  click_el "$(sfc_trans_el "$1")" || { g_err "no transition $1"; return 1; }
  wait_js "$(sfc_trans_el "$1").closest('g.trans').classList.contains('selected')" 3 || { g_err "transition $1 did not select"; return 1; }
}

# sfc_init — the Empty-file banner's "initialize" (a 0-byte .sfc): writes a
# PROGRAM skeleton with INITIAL_STEP Start.
sfc_init() {
  click_button initialize || return 1
  sfc_wait "$(sfc_step_el Start)" && assert_file_contains "$G_FILE" 'INITIAL_STEP +Start'
}

# _sfc_form_field <n> — the add form's n-th text input (0-based).
_sfc_form_input() { printf '[...doc.querySelectorAll(".addform input.nx-input")][%d]' "$1"; }

# sfc_add_step <after-step|-> <name> [condition] — "+ step" with
# <after-step> selected CHAINS: the new step under it plus TRANSITION FROM
# <after-step> TO <name> := <condition> (the form's second field, TRUE by
# default). With nothing selected (-) it is a free step.
sfc_add_step() {
  local after=$1 name=$2 cond=${3:-}
  if [[ $after != - ]]; then sfc_select_step "$after" || return 1
  else click_el 'doc.querySelector("svg.chart")' 0.95 0.95; fi
  click_button "+ step" || return 1
  wait_js 'doc.activeElement?.matches(".addform input")' 4 || { g_err "the Add step form did not take focus"; return 1; }
  g_key ctrl+a; g_type "$name"
  if [[ $after != - && -n $cond ]]; then
    click_el "$(_sfc_form_input 1)" || { g_err "the Add step form has no condition field"; return 1; }
    g_key ctrl+a; g_type "$cond"
  fi
  g_key Return
  sfc_wait "$(sfc_step_el "$name")" || return 1
  assert_file_contains "$G_FILE" "STEP +$name\\b" || return 1
  [[ $after == - ]] || assert_file_contains "$G_FILE" "FROM +$after +TO +$name\\b"
}

# _sfc_pick <step> — in the add form's focused "to step" <select>, move to
# <step> (or to "other… (new step)" and type the name) with arrow keys: a
# closed <select> takes Up/Down without opening its popup, which xdotool
# could not click into reliably anyway.
_sfc_pick() {
  local want=$1 cur idx
  read -r cur idx <<<"$(js "(() => { const s = doc.querySelector('.addform select'); if (!s) return '-1 -1'; const o = [...s.options].map(o => o.value); let i = o.indexOf($(_q "$want")); if (i < 0) i = o.length - 1; return s.selectedIndex + ' ' + i; })()" | tr -d '"')"
  (( cur >= 0 )) || { g_err "no step picker in the form"; return 1; }
  while (( cur < idx )); do g_key Down; ((cur++)); done
  while (( cur > idx )); do g_key Up; ((cur--)); done
  if ! js_true "[...doc.querySelector('.addform select').options].some(o => o.value === $(_q "$want"))"; then
    g_key Tab; g_key ctrl+a; g_type "$want"
  fi
}

# sfc_add_transition <from> <to> [condition] — "+ transition" from the
# selected step. A <to> that is not a step yet goes through the picker's
# "other… (new step)", which writes the STEP along with the TRANSITION (it
# wrote the transition alone before vscode-iec's sfc-chain fix —
# GESTURE-FINDINGS, SFC 7).
sfc_add_transition() {
  local from=$1 to=$2 cond=${3:-TRUE} new=
  G_WHAT="transition $from->$to"
  js_true "$(sfc_step_el "$to")" || new=1
  sfc_select_step "$from" || return 1
  click_button "+ transition" || return 1
  wait_js 'doc.activeElement?.matches(".addform select")' 4 || { g_err "the transition form did not take focus"; return 1; }
  _sfc_pick "$to" || return 1
  # the condition is the form's last input
  click_el '[...doc.querySelectorAll(".addform input.nx-input")].pop()' || return 1
  g_key ctrl+a; g_type "$cond"; g_key Return
  sfc_wait "$(sfc_trans_el "$from->$to")" || return 1
  [[ -z $new ]] || assert_file_contains "$G_FILE" "STEP +$to:" || return 1
  assert_file_contains "$G_FILE" "FROM +$from +TO +$to\\b"
}

# sfc_add_transition_new_step <from> <to> [condition] — the documented
# gesture for growing a chart: "+ transition" → "other… (new step)" → type
# the name. <to> must NOT exist yet; both the STEP and the TRANSITION must
# land in the file, and no orphan chip may be left on the chart.
sfc_add_transition_new_step() {
  G_WHAT="new step $2 via + transition"
  js_true "$(sfc_step_el "$2")" && { g_err "step $2 already exists"; return 1; }
  sfc_add_transition "$@" || return 1
  sfc_wait "$(sfc_step_el "$2")" || return 1
  js_true '!doc.querySelector("svg.chart g.orphan")' || { g_err "an orphan chip is on the chart"; return 1; }
  assert_file_contains "$G_FILE" "^ *STEP +$2:" && assert_file_contains "$G_FILE" "TRANSITION +FROM +$1 +TO +$2\\b"
}

# sfc_add_transition_condition <From->To> <ST condition> — double-click the
# transition's condition text, type over it.
sfc_add_transition_condition() {
  dclick_el "$(sfc_trans_el "$1" cond)" || { g_err "no transition $1"; return 1; }
  float_edit "$2" || return 1
  local from=${1%%->*} to=${1##*->}
  sfc_wait "$(sfc_trans_el "$1" cond)?.textContent.includes($(_q "$2"))" || return 1
  assert_file_contains "$G_FILE" "$(printf '%s' "$2" | sed 's/[][\.*^$()+?{}|]/\\&/g')"
}

# sfc_add_action <step> <qualifier> <target> [time] — the step's "+ action"
# row: "Q target" or "Q target(T#5S)".
sfc_add_action() {
  local step=$1 q=$2 target=$3 t=${4:-} txt
  txt="$q $target${t:+($t)}"
  click_el "$(sfc_step_el "$step")?.querySelector('g.assocadd text')" || { g_err "no + action on $step"; return 1; }
  float_edit "$txt" || return 1
  sfc_wait "[...($(sfc_step_el "$step")).querySelectorAll('text.assoctarget')].some(t => t.textContent.startsWith($(_q "$target")))" || return 1
  assert_file_contains "$G_FILE" "$target"
}

# sfc_add_alt_branch <from> <to> [condition] — an alternative (OR)
# divergence out of <from>: select the step, "+ alt branch" (another
# transition out of it). A new <to> goes through "other… (new step)".
sfc_add_alt_branch() {
  local from=$1 to=$2 cond=${3:-TRUE} new=
  G_WHAT="alt branch $from->$to"
  js_true "$(sfc_step_el "$to")" || new=1
  sfc_select_step "$from" || return 1
  click_button "+ alt branch" || return 1
  wait_js 'doc.activeElement?.matches(".addform select")' 4 || { g_err "the alt-branch form did not take focus"; return 1; }
  _sfc_pick "$to" || return 1
  click_el '[...doc.querySelectorAll(".addform input.nx-input")].pop()' || return 1
  g_key ctrl+a; g_type "$cond"; g_key Return
  sfc_wait "$(sfc_trans_el "$from->$to")" || return 1
  [[ -z $new ]] || assert_file_contains "$G_FILE" "STEP +$to:" || return 1
  assert_file_contains "$G_FILE" "FROM +$from +TO +$to\\b"
}

# sfc_add_parallel_branch <From->To> <new step> — widen that transition
# into a simultaneous divergence with <new step> as a parallel leg.
sfc_add_parallel_branch() {
  sfc_select_trans "$1" || return 1
  click_button "+ parallel branch" || return 1
  wait_js 'doc.activeElement?.matches(".addform input")' 4 || { g_err "the parallel-branch form did not take focus"; return 1; }
  g_key ctrl+a; g_type "$2"; g_key Return
  sfc_wait "$(sfc_step_el "$2")" || return 1
  assert_file_contains "$G_FILE" "TO +\\(?[A-Za-z0-9_, ]*\\b$2\\b"
}

# sfc_join_step <From->To> <step> — "+ join": widen that transition's FROM
# with <step>, a simultaneous CONVERGENCE (FROM (From, step) TO To) that
# fires once every source is active. The form's picker lists the steps not
# already in FROM; the lift station's PostRun/Alternate join (beat 04) is
# this gesture (text-patched before vscode-iec's editor-ops-polish).
sfc_join_step() {
  local from=${1%%->*} to=${1##*->} step=$2 i
  G_WHAT="join $step into $1"
  sfc_select_trans "$1" || return 1
  click_button "+ join" || return 1
  wait_js 'doc.activeElement?.matches(".addform select")' 4 || { g_err "the join form did not take focus"; return 1; }
  js_true "[...doc.querySelector('.addform select').options].some(o => o.value === $(_q "$step"))" \
    || { g_err "the join picker does not offer $step"; return 1; }
  _sfc_pick "$step" || return 1
  g_key Return
  wait_js '!doc.querySelector(".addform")' 4 || { g_err "the join form did not close"; return 1; }
  # no new element to wait for on the chart: give the op its round trip
  for i in 1 2 3 4 5; do assert_file_contains "$G_FILE" "FROM +\\( *$from *, *$step *\\)" 2>/dev/null && break; done
  assert_file_contains "$G_FILE" "FROM +\\( *$from *, *$step *\\) +TO +$to\\b"
}

# sfc_rename_step <old> <new> — double-click the name, type over it.
sfc_rename_step() {
  dclick_el "$(sfc_step_el "$1")?.querySelector('text.stepname')" || { g_err "no step $1"; return 1; }
  float_edit "$2" || return 1
  sfc_wait "$(sfc_step_el "$2")" || return 1
  assert_file_contains "$G_FILE" "STEP +$2\\b"
}

# _sfc_sel_js <step | From->To> — true when that step / transition is the
# chart's selection.
_sfc_sel_js() {
  if [[ $1 == *'->'* ]]; then printf '!!(%s)?.closest("g.trans")?.classList.contains("selected")' "$(sfc_trans_el "$1")"
  else printf '!!(%s)?.classList.contains("selected")' "$(sfc_step_el "$1")"; fi
}
_sfc_gf() { [[ $G_FILE == /* ]] && echo "$G_FILE" || echo "$PROJ/$G_FILE"; }
_sfc_sel_now() { js '[...doc.querySelectorAll("svg.chart .selected")].map(g => g.dataset.id).join(",") || "nothing"' | tr -d '"'; }

# sfc_keynav <step> <keys> <expect> — select <step>, press the arrow keys
# (xdotool names, "Down Down Right"), and the selection must land on
# <expect>: a step, or a From->To transition. The arrows walk the chart
# along its flow (#76): ↓ step → its first transition → that transition's
# leftmost target, ↑ back, ← → to the neighbouring step or alternative
# branch. Walking writes nothing.
sfc_keynav() {
  local step=$1 keys=$2 want=$3 k before
  G_WHAT="$keys from $step"
  g_save; before=$(md5sum <"$(_sfc_gf)")
  sfc_select_step "$step" || return 1
  for k in $keys; do g_key "$k"; done
  wait_js "$(_sfc_sel_js "$want")" 3 || { g_err "$keys from $step selected $(_sfc_sel_now), not $want"; return 1; }
  g_save
  [[ $(md5sum <"$(_sfc_gf)") == "$before" ]] || { g_err "walking the chart changed $G_FILE"; return 1; }
}

# sfc_name_transition <From->To> <name> — select the transition, F2, type
# the name: TRANSITION <name> FROM …, drawn above its condition (#76).
sfc_name_transition() {
  G_WHAT="name $1 $2"
  sfc_select_trans "$1" || return 1
  g_key F2
  float_edit "$2" || return 1
  sfc_wait "[...doc.querySelectorAll('svg.chart text.tname')].some(t => t.textContent.trim() === $(_q "$2"))" || return 1
  assert_file_contains "$G_FILE" "TRANSITION +$2 +FROM\\b"
}

# _sfc_trans_line <From->To> — the file line of that transition's header
# (FROM and TO may be step-sets holding the names).
_sfc_trans_line() {
  local from=${1%%->*} to=${1##*->}
  grep -nE "^ *TRANSITION\\b.*FROM +\\(?[A-Za-z0-9_, ]*\\b$from\\b[A-Za-z0-9_, ]*\\)? +TO +\\(?[A-Za-z0-9_, ]*\\b$to\\b" "$(_sfc_gf)" | head -1 | cut -d: -f1
}

# sfc_reorder_branch <From->To> <left|right> [key|button] — move an
# alternative branch earlier (left: higher priority) or later among the
# transitions sharing its source (#181): Alt+←/→, or the palette's
# "◀ priority" / "priority ▶". Priority is file order, so the header line
# must move that way; the transition stays selected for the next press.
sfc_reorder_branch() {
  local tr=$1 dir=$2 how=${3:-key} before after i
  G_WHAT="reorder $tr $dir"
  sfc_select_trans "$tr" || return 1
  g_save; before=$(_sfc_trans_line "$tr")
  [[ -n $before ]] || { g_err "no TRANSITION $tr in $G_FILE"; return 1; }
  if [[ $how == key ]]; then g_key "alt+$([[ $dir == left ]] && echo Left || echo Right)"
  else click_button "$([[ $dir == left ]] && echo '◀ priority' || echo 'priority ▶')" || return 1; fi
  for i in 1 2 3 4 5 6; do
    g_save; after=$(_sfc_trans_line "$tr")
    [[ -n $after && $after != "$before" ]] && break
  done
  if [[ $dir == left ]]; then (( after < before )) || { g_err "$tr stayed at line $before (now ${after:-?}): not moved earlier"; return 1; }
  else (( after > before )) || { g_err "$tr stayed at line $before (now ${after:-?}): not moved later"; return 1; }; fi
  wait_js "$(_sfc_sel_js "$tr")" 5 || { g_err "after the move the selection is $(_sfc_sel_now), not $tr"; return 1; }
}

# sfc_assoc_el <step> <target> — <step>'s association row naming <target>.
sfc_assoc_el() { printf '[...(%s)?.querySelectorAll("g.assocrow") ?? []].find(r => r.querySelector("text.assoctarget")?.textContent.startsWith(%s))' "$(sfc_step_el "$1")" "$(_q "$2")"; }

# sfc_create_action <step> <action> <ST body> — <step> associates <action>,
# which is no ACTION (nor variable) yet: double-click its row, the ST-body
# editor opens, type the body, Ctrl+Enter — the ACTION block is written
# (#182). (sfc_add_action <step> N <action> first.)
sfc_create_action() {
  local step=$1 act=$2 body=$3 first
  G_WHAT="ACTION $act from $step"
  dclick_el "$(sfc_assoc_el "$step" "$act")?.querySelector('text.assoctarget')" || { g_err "no association $act on $step"; return 1; }
  wait_js 'doc.activeElement?.tagName === "TEXTAREA"' 5 || { g_err "double-click on $step's $act row opened $(js 'doc.activeElement?.tagName ?? "nothing"'), not the ST-body editor"; return 1; }
  g_key ctrl+a; g_type "$body"; g_key ctrl+Return; sleep 1
  assert_file_contains "$G_FILE" "^ *ACTION +$act *:" || return 1
  first=$(head -1 <<<"$body" | sed 's/[][\.*^$()+?{}|]/\\&/g')
  assert_file_contains "$G_FILE" "$first"
}

# sfc_declare <name> <type> [ext|local|const] [init] — the chart's "vars"
# panel (shared with FBD/LD): the section toggle cycles ext → local → const
# (VAR CONSTANT, #180), then name, type, initial value, Enter. The panel
# stays open.
sfc_declare() {
  local name=$1 typ=$2 sec=${3:-ext} init=${4:-} i re
  G_WHAT="declare $name ($sec)"
  js_true 'doc.querySelector(".addrow")' || click_button vars || return 1
  wait_js 'doc.querySelector(".addrow input.grow")' 4 || { g_err "the vars panel did not open"; return 1; }
  for i in 1 2 3; do
    [[ $(js 'doc.querySelector(".addrow button.toggle")?.textContent.trim()' | tr -d '"') == "$sec" ]] && break
    click_el 'doc.querySelector(".addrow button.toggle")' || return 1
  done
  [[ $(js 'doc.querySelector(".addrow button.toggle")?.textContent.trim()' | tr -d '"') == "$sec" ]] || { g_err "the section toggle has no $sec"; return 1; }
  click_el 'doc.querySelector(".addrow input.grow")' || return 1
  g_key ctrl+a; g_type "$name"
  click_el 'doc.querySelector(".addrow .typefield input")' || return 1
  g_key ctrl+a; g_type "$typ"; g_key Escape; sleep 0.3
  if [[ -n $init ]]; then
    click_el 'doc.querySelector(".addrow input.initfield")' || { g_err "the vars panel has no initial-value field"; return 1; }
    g_key ctrl+a; g_type "$init"
  fi
  click_el 'doc.querySelector(".addrow button.add")' || return 1
  sleep 1.5
  re=$(printf '%s' "$typ${init:+ := $init}" | sed 's/[][\.*^$()+?{}|]/\\&/g')
  assert_file_contains "$G_FILE" "^ *$name *: *$re *;" || return 1
  [[ $sec != const ]] || assert_file_contains "$G_FILE" "^ *VAR +CONSTANT *$"
}

# ── Ladder ──────────────────────────────────────────────────────────────────
# LadderView.svelte: one <svg class="rsvg"> per rung, its name in
# <tspan class="rungname"> (plus a <title> child — read the text nodes
# only); elements are <g class="node"> with the tag in <text
# class="operand"> (a function block's operand is its instance name). Kind
# by shape: a coil draws <path class="post"> arcs, a contact <line
# class="post"> bars, an edge contact (+Tag / -Tag) the same bars around a
# <text class="edgemark"> P or N, an FB a <rect class="fbbox">, a function
# contact a <text class="fntext">. Insert points are <g class="spot" data-spot=JSON>.
#
# Palette-click semantics (paletteClick): with a RUNG selected (its name
# clicked) an item appends at the end of that rung's series (a coil: at the
# end of its coils); with an ELEMENT selected it goes right after it. Every
# new contact/coil is a "_" placeholder, retagged by double-click.

_LD_JS='const rungName = (s) => [...s.querySelector("tspan.rungname").childNodes].filter(n => n.nodeType === 3).map(n => n.textContent).join("").trim();
const rung = (n) => [...doc.querySelectorAll("svg.rsvg")].find(s => rungName(s) === n);
const kind = (g) => g.querySelector("rect.fbbox") ? "fb" : g.querySelector("text.fntext") ? "fn" : g.querySelector("path.post") ? "coil" : g.querySelector("text.edgemark") ? "edge" : "contact";
const operand = (g) => (g.querySelector("text.operand")?.textContent ?? g.querySelector("text.fntext")?.textContent ?? "").trim();'

ld_rung_el() { printf '(() => { %s return rung(%s); })()' "$_LD_JS" "$(_q "$1")"; }
ld_rungname_el() { printf '(() => { %s return rung(%s)?.querySelector("tspan.rungname"); })()' "$_LD_JS" "$(_q "$1")"; }
# ld_node_el <rung> <kind|*> <operand> [nth, default the LAST match] — its
# <rect class="hit"> (the node's own click target).
ld_node_el() {
  printf '(() => { %s const m = [...(rung(%s)?.querySelectorAll("g.node") ?? [])].filter(g => (%s === "*" || kind(g) === %s) && operand(g) === %s); const g = m.at(%s); return g?.querySelector("rect.hit") ?? g; })()' \
    "$_LD_JS" "$(_q "$1")" "$(_q "$2")" "$(_q "$2")" "$(_q "$3")" "${4:--1}"
}
ld_count() { js "(() => { $_LD_JS return [...(rung($(_q "$1"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === $(_q "$2") && operand(g) === $(_q "$3")).length; })()"; }

# ld_rung_text <rung> — the rung's text in the saved file (RUNG line to the
# line before the next RUNG / comment / END_LD), one line.
ld_rung_text() {
  local f=$G_FILE; [[ $f == /* ]] || f=$PROJ/$f
  awk -v r="$1" '$1 == "RUNG" { on = ($2 == r || $2 == r ":") } /^ *(\/\/|END_LD)/ { on = 0 } on' "$f" | tr -s ' \n' ' '
}
# ld_assert_rung <rung> <ERE> — save, then match the rung's text.
ld_assert_rung() {
  g_save
  local t; t=$(ld_rung_text "$1")
  grep -Eq -- "$2" <<<"$t" || { g_err "rung $1 is '$t' — no /$2/"; return 1; }
}

ld_wait() { wait_js "$1" "${2:-10}" || { g_err "the ladder never showed the edit (${G_WHAT:-?})"; return 1; }; }

ld_select_rung() {
  click_el "$(ld_rungname_el "$1")" || { g_err "no rung $1"; return 1; }
}

# ld_palette <label> — click a palette button (⊣ ⊢, ⊣/⊢, FN( ), FB…,
# [ | ], ( ), (S), (R), //, + rung). A press-and-release without movement
# is the palette's click-append; any drift past 5 px would start a drag.
ld_palette() {
  click_el "[...doc.querySelectorAll('.palette button')].find(b => b.textContent.trim() === $(_q "$1"))" \
    || { g_err "no palette button $1"; return 1; }
}

# _ld_retag <rung> <kind> <tag> — double-click the rung's newest "_" of
# <kind>, type the tag.
_ld_retag() {
  dclick_el "$(ld_node_el "$1" "$2" _)" || { g_err "no placeholder $2 in rung $1"; return 1; }
  float_edit "$3" || return 1
  ld_wait "$(ld_node_el "$1" "$2" "$3")"
}

# ld_add_rung [name] — "+ rung" (appends rungN at the bottom, with a "( _ )"
# coil), then renames it by double-clicking its name.
ld_add_rung() {
  local name=${1:-} before new
  G_WHAT="+ rung"
  before=$(js "(() => { $_LD_JS return [...doc.querySelectorAll('svg.rsvg')].map(rungName).join(' '); })()" | tr -d '"')
  ld_palette "+ rung" || return 1
  ld_wait "doc.querySelectorAll('svg.rsvg').length > $(wc -w <<<"$before")" || return 1
  new=$(js "(() => { $_LD_JS return [...doc.querySelectorAll('svg.rsvg')].map(rungName).filter(n => !$(printf '%s' "$before" | python3 -c 'import json,sys; print(json.dumps(sys.stdin.read().split()))').includes(n))[0]; })()" | tr -d '"')
  [[ -n $new ]] || { g_err "no new rung appeared"; return 1; }
  if [[ -n $name && $name != "$new" ]]; then
    dclick_el "$(ld_rungname_el "$new")" || return 1
    float_edit "$name" || return 1
    ld_wait "$(ld_rung_el "$name")" || return 1
  fi
  assert_file_contains "$G_FILE" "RUNG +${name:-$new}\\b"
}

# ld_add_contact <rung> <tag> [nc] — appended at the end of the rung's
# series (select the rung, palette ⊣ ⊢ / ⊣/⊢, retag the placeholder).
ld_add_contact() {
  local rung=$1 tag=$2 nc=${3:-} n0
  G_WHAT="contact $tag on $rung"
  n0=$(ld_count "$rung" contact _)
  ld_select_rung "$rung" || return 1
  ld_palette "$([[ $nc == nc ]] && echo '⊣/⊢' || echo '⊣ ⊢')" || return 1
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > $n0; })()" || return 1
  _ld_retag "$rung" contact "$tag" || return 1
  ld_assert_rung "$rung" "$([[ $nc == nc ]] && echo "/$tag\\b" || echo "(^|[ [|])$tag\\b")"
}

# ld_add_coil <rung> <tag> [set|reset] — a fresh rung's "( _ )" is used if
# there is one; otherwise the palette's ( ) / (S) / (R) appends a coil.
# The mode of the reused placeholder is set with the M key (normal → S → R).
ld_add_coil() {
  local rung=$1 tag=$2 mode=${3:-} n0 i
  G_WHAT="coil $tag on $rung"
  n0=$(ld_count "$rung" coil _)
  if (( n0 == 0 )); then
    ld_select_rung "$rung" || return 1
    case $mode in set) ld_palette "(S)" ;; reset) ld_palette "(R)" ;; *) ld_palette "( )" ;; esac || return 1
    ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'coil' && operand(g) === '_').length > 0; })()" || return 1
  elif [[ -n $mode ]]; then
    click_el "$(ld_node_el "$rung" coil _)" || return 1
    for ((i = 0; i < $([[ $mode == set ]] && echo 1 || echo 2); i++)); do g_key m; sleep 0.8; done
  fi
  _ld_retag "$rung" coil "$tag" || return 1
  case $mode in
    set) ld_assert_rung "$rung" "\\( *S +$tag *\\)" ;;
    reset) ld_assert_rung "$rung" "\\( *R +$tag *\\)" ;;
    *) ld_assert_rung "$rung" "\\( *$tag *\\)" ;;
  esac
}

# ld_add_block <rung> <TYPE> [instance] [args] — the palette's FB… picker
# (vscode-iec with the ladder FB picker; the 0.11.1 palette had TON and CTU
# buttons only): select the rung (the block appends at its end), FB…, type
# the block type into the picker's filter and click it in the list — the
# standard blocks, then the project's own (a library FB such as blocks.st's
# RateOfChange) — then type <instance> over the prefilled next-free name and
# <args> over the prefilled arguments, and insert.
ld_add_block() {
  local rung=$1 type=$2 inst=${3:-} args=${4:-} got before item
  G_WHAT="$type on $rung"
  before=$(js "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'fb').map(operand); })()")
  ld_select_rung "$rung" || return 1
  ld_palette "FB…" || return 1
  wait_js 'doc.activeElement?.classList.contains("fbfilter")' 5 || { g_err "the FB picker did not open (or its filter has no focus)"; return 1; }
  g_type "$type"
  item="[...doc.querySelectorAll('.fbpick button.fbitem')].find(b => b.dataset.type === $(_q "$type"))"
  wait_js "$item" 3 || { g_err "the FB picker does not list $type"; return 1; }
  click_el "$item" || return 1
  if [[ -n $inst ]]; then
    click_el 'doc.querySelector(".fbpick input.fbinst")' || return 1
    g_key ctrl+a; g_type "$inst"
  fi
  if [[ -n $args ]]; then
    click_el 'doc.querySelector(".fbpick input.fbargs")' || return 1
    g_key ctrl+a; g_type "$args"
  fi
  click_el 'doc.querySelector(".fbpick button.fbinsert")' || return 1
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'fb').length > $before.length; })()" || return 1
  got=$(js "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'fb').map(operand).filter(n => !$before.includes(n))[0]; })()" | tr -d '"')
  [[ -z $inst || $inst == "$got" ]] || { g_err "the $type landed as '$got', not '$inst'"; return 1; }
  ld_assert_rung "$rung" "(^|[ [|])$got *: *$type\\b" || return 1
  [[ -z $args ]] || ld_assert_rung "$rung" "$got *: *$type *\\( *$(sed 's/[][\\.*^$()|+?{}]/\\&/g' <<<"${args%%,*}")"
}

# ld_rename_block <rung> <old> <new> — double-click the FB's instance name
# (its header; the body edits the arguments), type the new name. The rung's
# declaration and every reference in the program follow, as one edit.
ld_rename_block() {
  local rung=$1 old=$2 new=$3
  G_WHAT="rename $old to $new on $rung"
  dclick_el "$(ld_node_el "$rung" fb "$old")?.closest('g.node')?.querySelector('text.inst')" || { g_err "no block $old on $rung"; return 1; }
  float_edit "$new" || return 1
  ld_wait "$(ld_node_el "$rung" fb "$new")" || return 1
  ld_assert_rung "$rung" "(^|[ [|])$new *: *" || return 1
  if grep -Eqi "(^|[^A-Za-z0-9_.#])$old([^A-Za-z0-9_]|$)" <(sed 's/(\*.*\*)//g; s://.*$::' "$([[ $G_FILE == /* ]] && echo "$G_FILE" || echo "$PROJ/$G_FILE")" | grep -v '^ *RUNG'); then
    g_err "$old is still referenced after the rename"; return 1
  fi
}

# ld_declare <name> [VAR_EXTERNAL|VAR] — the palette's amber "declare …"
# offer (it appears while a rung names something the program doesn't
# declare): open it, pick the section on <name>'s row (VAR_EXTERNAL is only
# offered for a nautilus.yaml tag, typed from the manifest).
ld_declare() {
  local name=$1 section=${2:-VAR_EXTERNAL} btn
  G_WHAT="declare $name in $section"
  btn="[...doc.querySelectorAll('.declpop button.declbtn')].find(b => b.dataset.name === $(_q "$name") && b.dataset.section === $(_q "$section"))"
  js_true "$btn" || { click_el 'doc.querySelector(".palette button.declare")' || { g_err "no declare offer in the palette"; return 1; }; }
  wait_js "$btn" 3 || { g_err "the declare offer has no $section for $name"; return 1; }
  click_el "$btn" || return 1
  ld_wait "!($btn)" || return 1
  assert_file_contains "$G_FILE" "^ *$name *: *[A-Za-z_]+ *;"
}

# ld_add_branch <rung> <around-tag> [leg-tag] — select the contact <around-
# tag> and press B: it is wrapped in a parallel branch (an OR around it)
# whose new second leg holds a "_" contact; with <leg-tag>, that placeholder
# is retagged. (The palette's [ | ] instead appends an empty two-leg branch
# at the end of the series; B is the gesture for "OR around this".)
ld_add_branch() {
  local rung=$1 around=$2 leg=${3:-} n0
  G_WHAT="branch around $around on $rung"
  n0=$(ld_count "$rung" contact _)
  click_el "$(ld_node_el "$rung" contact "$around")" || { g_err "no contact $around on $rung"; return 1; }
  g_key b
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > $n0; })()" || return 1
  if [[ -n $leg ]]; then
    _ld_retag "$rung" contact "$leg" || return 1
    ld_assert_rung "$rung" "\\[ *$around *\\| *$leg *\\]"
  else
    ld_assert_rung "$rung" "\\[ *$around *\\| *_ *\\]"
  fi
}

# ld_delete_last_coil <rung> [tag, default "_"] — select the rung's only
# coil and press Delete. On a rung that calls a function block the coil
# simply goes (the block is what the rung drives; permissives.ld's
# p101start ends in m101:MotorStarter(...)) — it refused with "a rung
# needs a coil" before vscode-iec's editor-ops-polish.
ld_delete_last_coil() {
  local rung=$1 tag=${2:-_}
  G_WHAT="delete the last coil on $rung"
  [[ $(ld_count "$rung" coil "$tag") == 1 ]] || { g_err "rung $rung has no single coil $tag"; return 1; }
  click_el "$(ld_node_el "$rung" coil "$tag")" || return 1
  g_key Delete
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'coil').length === 0; })()" || return 1
  # ends in a block call's ")" — not a standalone "( X )" coil
  ld_assert_rung "$rung" "[A-Za-z0-9_] *: *[A-Za-z_][A-Za-z0-9_]* *\\(.*\\) *$" || return 1
  local t; t=$(ld_rung_text "$rung")
  ! grep -Eq '(^| )\( *([SRPN] +)?[A-Za-z_][A-Za-z0-9_.]* *\) *$' <<<"$t" || { g_err "rung $rung still ends in a coil: $t"; return 1; }
}

# ld_move_element <rung> <element> <target-rung> [before-element] — drag a
# contact or coil (named by its tag) out of <rung> and drop it on an insert
# spot of <target-rung>: in front of [before-element] (any element of that
# rung, named by its tag, instance or function: the spot in the same series,
# at its index), or at the end of the rung's top-level series (a contact) or
# of its coils (a coil: the coil zone has one spot, so coils only append).
# <target-rung> = <rung> reorders within the rung.
# LadderView.svelte's node drag: pointerdown on the node, more than 5 px of
# travel, release on (or within 55 px of) a `g.spot` whose data-spot accepts
# that kind → ONE `move` op (lang/ld/edit.go opMove). A person can only make
# this drag with both ends on screen, so the ladder is scrolled and, if that
# is not enough, zoomed out (Ctrl+-) until they are.
# Read back from the saved rung texts: the element left the source rung (a
# reorder: it is still there once), and the target has it, written as
# before (NC / S / R kept), right in front of [before-element], or last in
# its series (a contact: followed by a coil or nothing; a coil: the last).
_ld_el_js() {  # <rung> <data-id> — the g.node, by its data-* (not the truncated operand)
  printf '[...doc.querySelectorAll("svg.rsvg g.node")].find(g => g.dataset.rung === %s && g.dataset.id === %s)' "$(_q "$1")" "$(_q "$2")"
}
_ld_el_count_js() { printf '[...doc.querySelectorAll("svg.rsvg g.node")].filter(g => g.dataset.rung === %s && g.dataset.id === %s).length' "$(_q "$1")" "$(_q "$2")"; }
_ld_el_count() { js "$(_ld_el_count_js "$1" "$2")"; }
# _ld_spot_js <rung> <insert|coil> <series as JSON> <index|max>
_ld_spot_js() {
  local want=$4; [[ $want == max ]] && want='"max"'
  printf '(() => { const m = [...doc.querySelectorAll("g.spot")].map(g => { try { return [g, JSON.parse(g.dataset.spot)]; } catch { return null; } }).filter(x => x && x[1].rung === %s && x[1].spot.op === %s && (x[1].spot.op === "coil" || JSON.stringify(x[1].spot.series ?? []) === %s)); const want = %s; if (!m.length) return null; if (want === "max") return m.reduce((a, b) => (b[1].spot.index > a[1].spot.index ? b : a))[0]; return m.find(x => x[1].spot.index === want)?.[0] ?? null; })()' \
    "$(_q "$1")" "$(_q "$2")" "$(_q "$3")" "$want"
}
# _ld_both_on_screen <js a> <js b> — scroll each into view; zoom out until
# both are (a drag cannot scroll the pane on the way).
_ld_both_on_screen() {
  local i va vb
  for i in 1 2 3 4 5 6; do
    g_reveal "$1" 2>/dev/null; va=$(el_box "$1" | awk '{print $5}'); vb=$(el_box "$2" | awk '{print $5}')
    [[ $va == 1 && $vb == 1 ]] && return 0
    g_reveal "$2" 2>/dev/null; va=$(el_box "$1" | awk '{print $5}'); vb=$(el_box "$2" | awk '{print $5}')
    [[ $va == 1 && $vb == 1 ]] && return 0
    diagram_zoom out 1 2>/dev/null || break
  done
  g_err "the two ends of the drag are never on screen together"
}
ld_move_element() {
  local rung=$1 el=$2 to=$3 before=${4:-} node kind path spot src0 to0 n0 p series idx
  G_WHAT="move $el from $rung to $to${before:+ before $before}"
  node=$(_ld_el_js "$rung" "$el")
  read -r kind path <<<"$(js "(() => { const g = $node; return g ? g.dataset.kind + ' ' + (g.dataset.path ?? '') : ''; })()" | tr -d '"')"
  [[ -n $kind ]] || { g_err "no element $el on rung $rung"; return 1; }
  [[ $kind == contact || $kind == coil ]] || { g_err "$el on $rung is a $kind — this verb moves contacts and coils"; return 1; }
  if [[ $kind == coil ]]; then
    [[ -z $before ]] || { g_err "a coil only appends (the coil zone has one drop spot)"; return 1; }
    spot=$(_ld_spot_js "$to" coil '[]' max)
  elif [[ -n $before ]]; then
    local bpath
    bpath=$(js "(() => { const g = $(_ld_el_js "$to" "$before"); return g && g.dataset.kind !== 'coil' ? (g.dataset.path ?? '') : ''; })()" | tr -d '"')
    [[ -n $bpath ]] || { g_err "no series element $before on rung $to"; return 1; }
    idx=${bpath##*.}
    series=$([[ $bpath == *.* ]] && echo "[${bpath%.*}]" | tr '.' ',' || echo '[]')
    spot=$(_ld_spot_js "$to" insert "$series" "$idx")
  else
    spot=$(_ld_spot_js "$to" insert '[]' max)
  fi
  js_true "$spot" || { g_err "no drop spot on rung $to for $G_WHAT"; return 1; }
  g_save
  src0=$(ld_rung_text "$rung"); to0=$(ld_rung_text "$to")
  n0=$(_ld_el_count "$to" "$el")
  _ld_both_on_screen "($node)?.querySelector('rect.hit')" "$spot" || return 1
  p=$(el_at "($node)?.querySelector('rect.hit')") || { g_err "$el is not on screen"; return 1; }
  g_drag_to $p "$spot" || return 1
  if [[ $to != "$rung" ]]; then
    ld_wait "$(_ld_el_count_js "$to" "$el") > $n0" || return 1
  else
    ld_wait "($node)?.dataset.path !== $(_q "$path")" || return 1
  fi
  g_save
  python3 - "$src0" "$(ld_rung_text "$rung")" "$to0" "$(ld_rung_text "$to")" "$([[ $to == "$rung" ]] && echo same)" "$kind" "$el" "$before" <<'PY' >"$HOME/.g-why" || { g_err "$(cat "$HOME/.g-why")"; return 1; }
import re, sys
src0, src1, to0, to1, same, kind, el, before = sys.argv[1:9]
def toks(t):
    """A rung's text → its elements in order: (kind, name, text)."""
    t = re.sub(r"\(\*.*?\*\)", " ", t)
    t = re.sub(r"^\s*RUNG\s+\S+", "", t)
    out, i = [], 0
    while i < len(t):
        if t[i].isspace(): i += 1; continue
        if t[i] in "[|]": out.append(("br", t[i], t[i])); i += 1; continue
        m = re.match(r"\(\s*(?:[SRPN]\s+)?([A-Za-z_][\w.]*)\s*\)", t[i:])
        if m: out.append(("coil", m.group(1), re.sub(r"\s+", " ", m.group(0))));  i += m.end(); continue
        m = re.match(r"(?:([A-Za-z_]\w*)\s*:\s*)?([A-Za-z_]\w*)\(", t[i:])
        if m:
            j, d = i + m.end(), 1
            while j < len(t) and d: d += {"(": 1, ")": -1}.get(t[j], 0); j += 1
            out.append(("call", m.group(1) or m.group(2), t[i:j])); i = j; continue
        m = re.match(r"/?([A-Za-z_][\w.]*)", t[i:])
        if m: out.append(("contact", m.group(1), m.group(0))); i += m.end(); continue
        i += 1
    return out
def fail(msg): print(msg); sys.exit(1)
def mine(ts): return [k for k, x in enumerate(ts) if x[0] == kind and x[1] == el]
S0, S1, T0, T1 = toks(src0), toks(src1), toks(to0), toks(to1)
if not mine(S0): fail((f"{el} was not on the source rung before the drag: {src0.strip()}"))
was = S0[mine(S0)[0]][2]
if same:
    if len(mine(T1)) != len(mine(T0)): fail((f"{el} count changed on the rung: {to1.strip()}"))
    if T1 == T0: fail((f"the rung did not change: {to1.strip()}"))
else:
    if len(mine(S1)) != len(mine(S0)) - 1: fail((f"{el} is still on the source rung: {src1.strip()}"))
    if len(mine(T1)) != len(mine(T0)) + 1: fail((f"{el} did not arrive on the target rung: {to1.strip()}"))
at = [k for k in mine(T1) if T1[k][2] == was]
if not at: fail((f"{was} arrived changed: {to1.strip()}"))
ok = False
for k in at:
    nxt = T1[k + 1] if k + 1 < len(T1) else None
    if before: ok |= nxt is not None and nxt[0] != "br" and nxt[1] == before
    elif kind == "coil": ok |= nxt is None
    else: ok |= nxt is None or nxt[0] == "coil"
if not ok:
    fail((f"{was} is not {'in front of ' + before if before else 'last in its series'}: {to1.strip()}"))
PY
}

# ── FBD ─────────────────────────────────────────────────────────────────────
# App.svelte on @xyflow/svelte: every block, chip and note is a
# <div class="svelte-flow__node" data-id=…>, ids from `naut fbd graph`:
#   f:<inst>        an FB instance (a1, roc)      b:w.<wire>  a block → wire
#   b:c.<coil>      the block feeding a coil      c:<tag>     a coil chip
#   v:<tag>         an input chip (v:TempC#2 …)   k:<n>       a constant
#   cm:<n>          a note
# and every pin a <div class="svelte-flow__handle source|target"
# data-handleid=<PIN>> ("" for a chip's single pin, "+" to append an input).
# Nodes are named here the way the picture names them: an instance, a wire,
# a tag — fbd_node_el tries id, f:, b:w., c:, v:, b:c. in that order.
# The "+ add" palette (Palette.svelte) inserts TEXT (insertStatement): a new
# block lands where auto-layout puts it — there is no drop-at-point.

fbd_node_el() {
  printf '(() => { const n = %s; const all = [...doc.querySelectorAll(".svelte-flow__node")]; for (const id of [n, "f:" + n, "b:w." + n, "c:" + n, "v:" + n, "b:c." + n, "g:in." + n, "g:out." + n]) { const e = all.find(x => x.dataset.id === id); if (e) return e; } return null; })()' "$(_q "$1")"
}
# fbd_pin_el <node.PIN | node> <source|target> — a handle. With no ".PIN"
# (a chip), its only handle of that direction.
fbd_pin_el() {
  local spec=$1 dir=$2 node pin
  if [[ $spec == *.* ]] && js_true "$(fbd_node_el "${spec%.*}")?.querySelector('.svelte-flow__handle.$dir[data-handleid=\"${spec##*.}\"]')"; then
    node=${spec%.*}; pin=${spec##*.}
  else node=$spec; pin=""; fi
  printf '%s?.querySelector(".svelte-flow__handle.%s[data-handleid=\\"%s\\"]")' "$(fbd_node_el "$node")" "$dir" "$pin"
}
fbd_wait() { wait_js "$1" "${2:-10}" || { g_err "the FBD never showed the edit (${G_WHAT:-?})"; return 1; }; }

# _fbd_palette <template label> <key=value>… — "+ add", pick the template,
# fill each named field (click it, select all, type), Enter.
_fbd_palette() {
  local label=$1 kv key val; shift
  # "+ add" TOGGLES the popover: only press it when it is not already open
  # (a template form left open counts — "back" returns to the list).
  if js_true 'doc.querySelector("label.field")'; then click_button back || return 1
  elif ! js_true '[...doc.querySelectorAll("button.item")].some(b => !b.closest(".suggest"))'; then click_button "+ add" || return 1; fi
  wait_js '[...doc.querySelectorAll("button.item")].some(b => !b.closest(".suggest"))' 3 || { g_err "the + add palette did not open"; return 1; }
  click_el "[...doc.querySelectorAll('button.item')].find(b => !b.closest('.suggest') && b.querySelector('span')?.textContent.trim() === $(_q "$label"))" \
    || { g_err "no palette template '$label'"; return 1; }
  for kv in "$@"; do
    key=${kv%%=*}; val=${kv#*=}
    click_el "[...doc.querySelectorAll('label.field')].find(l => l.querySelector('span')?.textContent.trim() === $(_q "$key"))?.querySelector('input')" \
      || { g_err "no field '$key' in '$label'"; return 1; }
    g_key ctrl+a; g_type "$val"
    # A suggesting field (tags, functions) drops a list over the fields
    # below it: Esc dismisses the list and stops there. On a PLAIN field Esc
    # reaches the popover and throws the form away — so only when a list is up.
    js_true 'doc.activeElement?.closest(".suggest")?.querySelector(".list")' && g_key Escape
  done
  click_el "$(button_el insert)" || return 1
  sleep 1
}

# fbd_add_block <FUNCTION|FB TYPE> <name> [inputs|args] [x y] — a block from
# the "+ add" palette, dragged (with x y, WINDOW coordinates at the rig's
# size) by its title to a pinned position afterwards.
#   A FUNCTION goes through "block → wire": <name> = <FUNCTION>(<inputs>),
#   inputs default "_, _" (open pins to wire later).
#   A FUNCTION BLOCK — a standard one (TON … RS, PID), a CamelCase project
#   block, or anything given `Pin := …` args — goes through "function block",
#   the picker (nautilus >= the fbd-fb-palette change): typed into its
#   filter, picked, instance <name>, and <args> typed over the catalog's
#   default (every input `_`) when given. The file must still parse after.
_FBD_STD_FBS=" TON TOF TP CTU CTD CTUD R_TRIG F_TRIG SR RS PID "
fbd_add_block() {
  local fn=$1 name=$2 inputs=${3:-} x=${4:-} y=${5:-}
  if [[ $inputs == *":="* || $_FBD_STD_FBS == *" ${fn^^} "* || $fn =~ [a-z] ]]; then
    _fbd_add_fb "$fn" "$name" "$inputs" || return 1
  else
    G_WHAT="block $name = $fn"
    _fbd_palette "block → wire" "name=$name" "function=$fn" "inputs=${inputs:-_, _}" || return 1
    fbd_wait "$(fbd_node_el "$name")" || return 1
  fi
  if [[ -n $x && -n $y ]]; then
    local p; p=$(el_at "$(fbd_node_el "$name")?.querySelector('.title')") || return 1
    g_drag $p "$x" "$y"
  fi
  if [[ $G_WHAT == "fb $name"* ]]; then
    assert_file_contains "$G_FILE" "\\b$name *: *$fn *\\(" || return 1
    naut fbd graph "$([[ $G_FILE == /* ]] && echo "$G_FILE" || echo "$PROJ/$G_FILE")" >/dev/null \
      || { g_err "$G_FILE no longer parses after placing $name : $fn"; return 1; }
  else
    assert_file_contains "$G_FILE" "\\b$name *= *$fn *\\("
  fi
}

# _fbd_empty_point — "x y": a WINDOW point of empty FBD canvas with room
# for a block below-right of it (the pane is the hit all over a 240×150
# CSS px box there). Found in the webview's own coordinates, then mapped through
# the pane's box (el_box) — client → window is a scale and an offset.
_fbd_empty_point() {
  local c cx cy pl pt pw b wx wy ww wh v
  c=$(js '(() => {
    const pane = doc.querySelector(".svelte-flow__pane"); if (!pane) return "";
    const r = pane.getBoundingClientRect();
    const free = (x, y) => doc.elementFromPoint(x, y) === pane;
    // the whole 240×150 box below-right of the point, every 15 px
    const room = (x, y) => { for (let dy = -10; dy <= 150; dy += 15) for (let dx = -10; dx <= 240; dx += 15) if (!free(x + dx, y + dy)) return false; return true; };
    for (let y = r.top + r.height * 0.55; y > r.top + 30; y -= 12)
      for (let x = r.left + r.width * 0.55; x > r.left + 30; x -= 12)
        if (x + 250 < r.right && y + 160 < r.bottom && room(x, y)) return [x, y, r.left, r.top, r.width].map(Math.round).join(" ");
    return "";
  })()' | tr -d '"')
  [[ -n $c ]] || return 1
  read -r cx cy pl pt pw <<<"$c"
  b=$(el_box 'doc.querySelector(".svelte-flow__pane")') || return 1
  read -r wx wy ww wh v <<<"$b"
  awk -v cx="$cx" -v cy="$cy" -v pl="$pl" -v pt="$pt" -v pw="$pw" -v wx="$wx" -v wy="$wy" -v ww="$ww" \
    'BEGIN { k = ww / pw; printf "%d %d\n", wx + (cx - pl) * k, wy + (cy - pt) * k }'
}

# fbd_add_block_at <FUNCTION> <name> <x|auto> [y] [inputs] — a double-click on
# EMPTY canvas at window point x,y (auto: _fbd_empty_point) opens the "+ add" palette there, and the
# block → wire inserted from it lands there (#78, gesture finding 18): the
# new elements (the block, its open-pin chips) keep their auto-layout
# arrangement with its top-left at the click, pinned in (* @layout *). Read
# back: the block is pinned in the file, and on screen it sits right of /
# below the click, within its group — not wherever auto-layout had room.
fbd_add_block_at() {
  local fn=$1 name=$2 x=$3 y=${4:-} inputs=${5:-_, _} b bx by w h v f i
  G_WHAT="block $name = $fn at $x,$y"
  if [[ $x == auto ]]; then
    read -r x y <<<"$(_fbd_empty_point)"
    [[ -n $y ]] || { g_err "no empty canvas to double-click"; return 1; }
  fi
  g_dclick "$x" "$y"
  wait_js '[...doc.querySelectorAll("button.item")].some(b => !b.closest(".suggest"))' 3 \
    || { g_err "a double-click on the canvas at $x,$y did not open the palette (not empty canvas?)"; return 1; }
  _fbd_palette "block → wire" "name=$name" "function=$fn" "inputs=$inputs" || return 1
  fbd_wait "$(fbd_node_el "$name")" || return 1
  sleep 1.5   # the placement's setLayout round-trips
  b=$(el_box "$(fbd_node_el "$name")") || return 1
  read -r bx by w h v <<<"$b"
  (( bx >= x - 12 && bx <= x + 420 && by >= y - 12 && by <= y + 400 )) \
    || { g_err "$name is at $bx,$by on screen, not at/after the double-click $x,$y"; return 1; }
  f=$G_FILE; [[ $f == /* ]] || f=$PROJ/$f
  for i in 1 2 3; do
    g_save
    grep -Eq "^ *b:w\.$name [0-9-]+,[0-9-]+" "$f" && return 0
    sleep 1
  done
  g_err "$name is not pinned in the (* @layout *) block of $f"
}

# fbd_open_zoom [min, default 0.9] — the FBD editor's opening frame (#79,
# gesture finding 19): fitted only while that stays readable, else the
# readable floor (READABLE_ZOOM, viewFit.ts) on the diagram's top-left. Run
# right after ed_open_diagram: the viewport's scale must be ≥ <min>, and a
# pin handle at least 6 CSS px on screen.
fbd_open_zoom() {
  local min=${1:-0.9} vp tx ty k hw
  G_WHAT="FBD opening zoom ≥ $min"
  wait_js 'doc.querySelector(".svelte-flow__viewport")' 10 || { g_err "no FBD canvas"; return 1; }
  sleep 1
  vp=$(js "$_FBD_VP_JS" | tr -d '"')
  read -r tx ty k <<<"$vp"
  python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) >= float(sys.argv[2]) - 1e-3 else 1)' "$k" "$min" \
    || { g_err "the FBD opened at zoom $k, under the readable $min"; return 1; }
  hw=$(js '(() => { const h = doc.querySelector(".svelte-flow__node .svelte-flow__handle"); return h ? h.getBoundingClientRect().width : 0; })()' | tr -d '"')
  python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) >= 6 else 1)' "$hw" \
    || { g_err "a pin handle is $hw px on screen at the opening zoom"; return 1; }
}

# fbd_fit_all [max, default 0.9] — Ctrl+0 (with focus on empty canvas):
# the fit command still fits the WHOLE program, below the opening floor
# on a big one. The viewport's scale must end under <max>.
fbd_fit_all() {
  local max=${1:-0.9} p tx ty k
  G_WHAT="Ctrl+0 fits all (< $max)"
  p=$(_fbd_empty_point) || { g_err "no empty canvas to focus"; return 1; }
  g_click $p
  g_key ctrl+0; sleep 1
  read -r tx ty k <<<"$(js "$_FBD_VP_JS" | tr -d '"')"
  python3 -c 'import sys; sys.exit(0 if float(sys.argv[1]) < float(sys.argv[2]) else 1)' "$k" "$max" \
    || { g_err "after Ctrl+0 the FBD is at zoom $k, not under $max"; return 1; }
}

# _fbd_add_fb <TYPE> <inst> [args] — "+ add" → "function block" → the picker.
_fbd_add_fb() {
  local typ=$1 inst=$2 args=${3:-} item
  G_WHAT="fb $inst : $typ"
  if js_true 'doc.querySelector(".fbpick, label.field")'; then click_button back || return 1
  elif ! js_true '[...doc.querySelectorAll("button.item")].some(b => !b.closest(".suggest"))'; then click_button "+ add" || return 1; fi
  wait_js '[...doc.querySelectorAll("button.item")].some(b => !b.closest(".suggest"))' 3 || { g_err "the + add palette did not open"; return 1; }
  click_el "[...doc.querySelectorAll('button.item')].find(b => !b.closest('.suggest') && b.querySelector('span')?.textContent.trim() === 'function block')" \
    || { g_err "no 'function block' template in the + add palette (nautilus too old?)"; return 1; }
  wait_js 'doc.activeElement?.classList.contains("fbfilter")' 5 || { g_err "the FB picker did not open (or its filter has no focus)"; return 1; }
  g_type "$typ"
  item="[...doc.querySelectorAll('.fbpick button.fbitem')].find(b => b.dataset.type === $(_q "$typ"))"
  wait_js "$item" 3 || { g_err "the FB picker does not list $typ"; return 1; }
  click_el "$item" || return 1
  click_el 'doc.querySelector(".fbpick input.fbinst")' || return 1
  g_key ctrl+a; g_type "$inst"
  if [[ -n $args ]]; then
    click_el 'doc.querySelector(".fbpick input.fbargs")' || return 1
    g_key ctrl+a; g_type "$args"
  fi
  click_el 'doc.querySelector(".fbpick button.fbinsert")' || return 1
  sleep 1
  fbd_wait "$(fbd_node_el "$inst")" || return 1
}

# fbd_wire <from node.PIN> <to node.PIN> — drag output pin → input pin.
# Checked in the TEXT at the pin: the target statement's IN<n> argument (or
# its `PIN := …` for a named FB pin) must now name the source.
fbd_wire() {
  local from=$1 to=$2 a
  G_WHAT="wire $from → $to"
  a=$(el_settled "$(fbd_pin_el "$from" source)") || { g_err "no output pin $from"; return 1; }
  js_true "$(fbd_pin_el "$to" target)" || { g_err "no input pin $to"; return 1; }
  g_drag_to $a "$(fbd_pin_el "$to" target)" || return 1
  sleep 1.2
  _fbd_assert_pin "$to" "$from"
}

# _fbd_assert_pin <node.PIN> <source spec> — save, then check the pin's
# argument in the node's statement names the source (its last name part:
# a wire "low", a tag "PumpRun", an instance output "a1.Q" → "a1.Q").
# Only a call matches (NODE := FN(args)). A bare coil assignment with no
# function, `SpeedRef := lic.CV`, has no pin to find: check it with
# assert_file_contains "$G_FILE" 'SpeedRef *:= *lic\.CV' (it saves first).
_fbd_assert_pin() {
  local to=$1 from=$2 src
  src=$from
  [[ $from == *.OUT || $from == *. ]] && src=${from%.*}
  src=${src#*:}; src=${src#w.}; src=${src#c.}; src=${src#in.}
  g_save
  python3 - "$PROJ/$G_FILE" "${to%.*}" "${to##*.}" "$src" <<'PY2' || { g_err "$G_FILE: pin $to is not fed by $src"; return 1; }
import re, sys
text, node, pin, src = open(sys.argv[1]).read(), sys.argv[2], sys.argv[3], sys.argv[4]
node = node.split(":")[-1].removeprefix("w.").removeprefix("c.")
def args_of(call):
    depth, cur, out = 0, "", []
    for ch in call:
        if ch == "(": depth += 1
        if ch == ")": depth -= 1
        if ch == "," and depth == 0: out.append(cur.strip()); cur = ""; continue
        cur += ch
    out.append(cur.strip()); return out
for line in text.splitlines():
    m = re.match(r"\s*" + re.escape(node) + r"\s*(?:=|:=|:)\s*\w+\s*\((.*)\)\s*;?\s*$", line)
    if not m: continue
    a = args_of(m.group(1))
    named = {k.strip(): v.strip() for k, _, v in (x.partition(":=") for x in a if ":=" in x)}
    if pin in named: ok = named[pin] == src
    else:
        # A positional pin's place comes from the block's own pin list
        # (naut fbd graph): SEL is G, IN0, IN1 and LIMIT MN, IN, MX, so
        # "IN<n> is argument n" holds only for the IN1..INn blocks.
        idx = None
        try:
            import json, subprocess
            m = json.loads(subprocess.run(["naut", "fbd", "graph", sys.argv[1]], capture_output=True, text=True).stdout)
            for nd in m["nodes"]:
                if nd["id"] in ("b:w." + node, "b:c." + node) and pin in (nd.get("inputs") or []):
                    idx = nd["inputs"].index(pin)
        except Exception:
            pass
        if idx is None:
            n = re.match(r"IN(\d+)$", pin)
            idx = int(n.group(1)) - 1 if n else None
        ok = idx is not None and idx < len(a) and a[idx] == src
    sys.exit(0 if ok else 1)
sys.exit(1)
PY2
}

# fbd_add_tag_ref <tag> [to node.PIN] — the palette's "input reference
# (bare)": a chip for <tag>. The chip is only a LAYOUT entry until a wire
# makes it text, so with <to> it is wired straight into that pin (and the
# statement is what gets checked); without, it stays a ghost.
fbd_add_tag_ref() {
  local tag=$1 to=${2:-}
  G_WHAT="tag chip $tag"
  _fbd_palette "input reference (bare)" "name=$tag" || return 1
  fbd_wait "doc.querySelector('.svelte-flow__node[data-id=\"g:in.$tag\"]')" || return 1
  [[ -z $to ]] && return 0
  local a
  a=$(el_settled "doc.querySelector('.svelte-flow__node[data-id=\"g:in.$tag\"] .svelte-flow__handle.source')") || return 1
  js_true "$(fbd_pin_el "$to" target)" || { g_err "no input pin $to"; return 1; }
  g_drag_to $a "$(fbd_pin_el "$to" target)" || return 1
  sleep 1.2
  _fbd_assert_pin "$to" "$tag"
}

# fbd_add_comment <text> — the palette's "comment": a `// text` note.
fbd_add_comment() {
  G_WHAT="comment"
  _fbd_palette "comment" "text=$1" || return 1
  fbd_wait "[...doc.querySelectorAll('.svelte-flow__node')].some(n => n.dataset.id.startsWith('cm:') && n.textContent.includes($(_q "$1")))" || return 1
  assert_file_contains "$G_FILE" "// *$(printf '%s' "$1" | sed 's/[][\.*^$()+?{}|]/\\&/g')"
}

# fbd_add_network <title> — the palette's "network": a `NETWORK 'title'`
# line at the end of the body (#207); the statements added after it are
# that network's. Read back: the band draws with the title, the line is in
# the file.
fbd_add_network() {
  G_WHAT="network $1"
  _fbd_palette "network" "title=$1" || return 1
  fbd_wait "[...doc.querySelectorAll('[data-kind=\"network\"] .ntitle')].some(t => t.textContent.trim() === $(_q "$1"))" || return 1
  assert_file_contains "$G_FILE" "^ *NETWORK *'$(printf '%s' "$1" | sed 's/[][\.*^$()+?{}|]/\\&/g')'"
}

# fbd_eno_pins <node> — the EN/ENO pin gesture (#206): click the block's EN
# toggle; its EN and ENO pins draw (open until wired). View state only — the
# file does not change.
fbd_eno_pins() {
  local el; el=$(fbd_node_el "$1")
  G_WHAT="EN/ENO pins on $1"
  js_true "$el" || { g_err "no FBD node $1"; return 1; }
  click_el "($el)?.querySelector('.eno-toggle')" || { g_err "no EN toggle on $1 (nautilus too old?)"; return 1; }
  sleep 0.5
  js_true "($el)?.querySelector('.svelte-flow__handle.target[data-handleid=\"EN\"]') && ($el)?.querySelector('.svelte-flow__handle.source[data-handleid=\"ENO\"]')" \
    || { g_err "EN/ENO pins did not draw on $1"; return 1; }
}

# fbd_add_function <FUNCTION> <name> [inputs] — "block → wire" for ANY
# function name. fbd_add_block routes a CamelCase name to the FB picker (a
# project FUNCTION_BLOCK); a project FUNCTION (ScaleAnalog) is a block →
# wire too, so this verb never guesses.
fbd_add_function() {
  local fn=$1 name=$2 inputs=${3:-_, _}
  G_WHAT="block $name = $fn"
  _fbd_palette "block → wire" "name=$name" "function=$fn" "inputs=$inputs" || return 1
  fbd_wait "$(fbd_node_el "$name")" || return 1
  assert_file_contains "$G_FILE" "\\b$name *= *$fn *\\("
}

# fbd_add_coil <tag> <source> — the palette's "output reference" with a
# source: `<tag> := <source>` in one gesture (an FB output lic.CV, a wire,
# a tag). Read back as that statement.
fbd_add_coil() {
  local tag=$1 src=$2
  G_WHAT="coil $tag := $src"
  _fbd_palette "output reference" "name=$tag" "source=$src" || return 1
  fbd_wait "doc.querySelector('.svelte-flow__node[data-id=\"c:$tag\"]')" || return 1
  assert_file_contains "$G_FILE" "^ *$tag *:= *$(printf '%s' "$src" | sed 's/[][\.*^$()+?{}|]/\\&/g') *;? *$"
}

# fbd_declare <name> <type> [VAR_EXTERNAL|VAR] — the palette's "variable
# (external tag)" (or "local variable (retained)" for VAR): one declaration
# in the program's header. On a blank file the first one seeds the PROGRAM.
fbd_declare() {
  local name=$1 typ=$2 sec=${3:-VAR_EXTERNAL} label="variable (external tag)"
  [[ $sec == VAR ]] && label="local variable (retained)"
  G_WHAT="declare $name : $typ"
  _fbd_palette "$label" "name=$name" "type=$typ" || return 1
  sleep 0.5
  assert_file_contains "$G_FILE" "^ *$name *: *$typ *;"
}

# fbd_disconnect <node.PIN> — click the wire into <node>'s input PIN and press
# Delete: the editor posts a disconnect, which
# drops a named FB argument (`PIN := …`) outright. Read back: the node's
# statement no longer names PIN.
fbd_disconnect() {
  local spec=$1 node=${1%.*} pin=${1##*.} el id ax ay bx by
  G_WHAT="disconnect $spec"
  el=$(fbd_node_el "$node")
  js_true "$el" || { g_err "no FBD node $node"; return 1; }
  id=$(js "($el).dataset.id" | tr -d '"')
  local edge="[...doc.querySelectorAll('g.fbd-edge')].find(g => g.dataset.id.endsWith($(_q "->$id:$pin")))"
  js_true "$edge" || { g_err "no wire into $spec"; return 1; }
  # The wire is a symmetric bezier between the two handles, so it passes
  # through their midpoint (its bounding box's centre does not, when the
  # ends are at different heights); the target end carries the NOT toggle's
  # hit circle (FbdEdge.svelte), well clear of the midpoint.
  local from a b
  from=$(js "($edge).dataset.id.split('->')[0]" | tr -d '"')
  a=$(el_settled "[...doc.querySelectorAll('.svelte-flow__node')].find(n => n.dataset.id === $(_q "$from"))?.querySelector('.svelte-flow__handle.source')") || { g_err "no source handle on $from"; return 1; }
  b=$(el_at "$(fbd_pin_el "$spec" target)") || { g_err "no input pin $spec"; return 1; }
  read -r ax ay <<<"$a"; read -r bx by <<<"$b"
  g_click $(( (ax + bx) / 2 )) $(( (ay + by) / 2 )) || return 1
  g_key Delete
  sleep 1.2
  g_save
  python3 - "$PROJ/$G_FILE" "$node" "$pin" <<'PY2' || { g_err "$G_FILE: $node still has a $pin argument"; return 1; }
import re, sys
text, node, pin = open(sys.argv[1]).read(), sys.argv[2], sys.argv[3]
for line in text.splitlines():
    if re.match(r"\s*" + re.escape(node) + r"\s*:", line):
        sys.exit(1 if re.search(r"\b" + re.escape(pin) + r"\s*:=", line) else 0)
sys.exit(1)
PY2
}

# fbd_move_node <node> <dx> <dy> — drag a block (by its title bar) or a
# chip (by its body) <dx>,<dy> WINDOW pixels in the diagram editor. xyflow
# moves it, and App.svelte's onnodedragstop posts ONE setLayout op, which
# pins the node in the file's `(* @layout … *)` block under its render id,
# one `<id> <x>,<y>` line each, in FLOW units (lang/fbd/layout.go):
#     (* @layout
#       b:w.both 312,96
#     *)
# Read back two ways: on screen, the node's box moved by about the delta and
# stayed there (an unpinned node snaps back to auto-layout on the next
# render); on disk, its layout entry is its old flow position plus the delta
# in flow units (window px ÷ window px per flow px, measured off its box),
# less however far the viewport panned meanwhile: a drag that ends within
# ~40 px of the pane's edge AUTO-PANS (xyflow), and the node rides along —
# where it lands on screen is where it was dropped, but further in flow.
_FBD_VP_JS='(() => { const m = /translate\(([-0-9.e]+)px, *([-0-9.e]+)px\) *scale\(([-0-9.e]+)\)/.exec(doc.querySelector(".svelte-flow__viewport")?.style.transform ?? ""); return m ? m.slice(1, 4).join(" ") : "0 0 1"; })()'
fbd_move_node() {
  local node=$1 dx=$2 dy=$3 el id grip p px py b x0 y0 w0 h0 v x1 y1 w1 h1 fx fy cw i vp0 vp1
  G_WHAT="move $node by $dx,$dy"
  el=$(fbd_node_el "$node")
  js_true "$el" || { g_err "no FBD node $node"; return 1; }
  id=$(js "($el).dataset.id" | tr -d '"')
  grip="(($el).querySelector('.title') ?? ($el))"
  p=$(el_settled "$grip") || { g_err "$id is not on screen"; return 1; }
  b=$(el_box "$el") || return 1
  read -r x0 y0 w0 h0 v <<<"$b"
  # its flow position (xyflow's translate on the node) and flow width
  # (offsetWidth ignores the viewport's scale)
  read -r fx fy cw <<<"$(js "(() => { const e = $el; const m = /translate\\(([-0-9.e]+)px, *([-0-9.e]+)px\\)/.exec(e.style.transform); return m ? m[1] + ' ' + m[2] + ' ' + e.offsetWidth : ''; })()" | tr -d '"')"
  [[ -n $cw && $cw != 0 ]] || { g_err "no flow position on $id"; return 1; }
  vp0=$(js "$_FBD_VP_JS" | tr -d '"')
  read -r px py <<<"$p"
  if [[ $G_PACE == human ]]; then g_drag "$px" "$py" $((px + dx)) $((py + dy))
  else
    # xyflow measures a node drag from where it STARTED (past its 1 px
    # threshold), so g_drag's first 10 % step would be lost: start it with a
    # 2 px nudge, as a hand does, then carry
    xdotool mousemove --window "$WIN" "$px" "$py"; sleep 0.2; xdotool mousedown 1; sleep 0.2
    xdotool mousemove --window "$WIN" $((px + (dx > 0 ? 2 : dx < 0 ? -2 : 0))) $((py + (dy > 0 ? 2 : dy < 0 ? -2 : 0))); sleep 0.1
    for i in 1 2 3 4 5 6 7 8 9 10; do
      xdotool mousemove --window "$WIN" $((px + dx * i / 10)) $((py + dy * i / 10)); sleep 0.04
    done
    sleep 0.2; xdotool mouseup 1; sleep 0.6
  fi
  # the op round-trips (the network re-renders from the text): give it
  # time, then the node must still be where it was dropped
  sleep 1.5
  for i in 1 2 3 4 5 6 7 8 9 10; do
    b=$(el_box "$el") || { g_err "$id vanished after the drag"; return 1; }
    read -r x1 y1 w1 h1 v <<<"$b"
    python3 -c 'import sys; a = list(map(float, sys.argv[1:])); x0, y0, x1, y1, dx, dy = a; t = lambda d: 8 + abs(d) / 10; sys.exit(0 if abs(x1 - x0 - dx) <= t(dx) and abs(y1 - y0 - dy) <= t(dy) else 1)' \
      "$x0" "$y0" "$x1" "$y1" "$dx" "$dy" && break
    sleep 0.5
  done
  (( i < 10 )) || { g_err "$id is at $x1,$y1 on screen after the drag, not ≈ $((x0 + dx)),$((y0 + dy)) (it was at $x0,$y0)"; return 1; }
  vp1=$(js "$_FBD_VP_JS" | tr -d '"')
  local f=$G_FILE; [[ $f == /* ]] || f=$PROJ/$f
  for i in 1 2 3; do
    g_save
    python3 - "$f" "$id" "$fx" "$fy" "$cw" "$w0" "$dx" "$dy" $vp0 $vp1 <<'PY' >"$HOME/.g-why" && return 0
import re, sys
text, nid = open(sys.argv[1]).read(), sys.argv[2]
fx, fy, cw, w0, dx, dy, tx0, ty0, s0, tx1, ty1, s1 = map(float, sys.argv[3:15])
k = w0 / cw  # window px per flow px
# the drag's own travel, less the auto-pan (CSS px ÷ scale = flow px)
ex, ey = fx + dx / k - (tx1 - tx0) / s1, fy + dy / k - (ty1 - ty0) / s1
tol = lambda d: (8 + abs(d) / 10) / k
m = re.search(r"\(\*\s*@layout\b(.*?)\*\)", text, re.S)
if not m: print(f"no (* @layout *) block — {nid} was not pinned"); sys.exit(1)
parts = m.group(1).split()
got = dict(zip(parts[0::2], parts[1::2]))
if nid not in got: print(f"the @layout block has no {nid} ({' '.join(got) or 'empty'})"); sys.exit(1)
x, y = map(int, got[nid].split(","))
if abs(x - ex) > tol(dx) or abs(y - ey) > tol(dy):
    print(f"{nid} is pinned at {x},{y}, not ≈ {ex:.0f},{ey:.0f} (was at {fx:.0f},{fy:.0f}, dragged {dx / k:.0f},{dy / k:.0f} flow px, auto-panned {(tx1 - tx0) / s1:.0f},{(ty1 - ty0) / s1:.0f})"); sys.exit(1)
PY
    sleep 1
  done
  g_err "$(cat "$HOME/.g-why")"
}

# ── Mimic ───────────────────────────────────────────────────────────────────
# EditorCanvas.svelte: the canvas is a <div class="canvas"> at the file's
# canvas size, CSS-scaled to fit; equipment are <div class="eq"> in the
# file's `equipment` order (no id in the DOM — the verbs read the order from
# the saved file); port dots are <circle class="port"> whose <title> starts
# "<port name> ·", drawn while a tool that needs them (+ Pipe) is armed.
# Coordinates in these verbs are the FILE's canvas coordinates — the same
# numbers the JSON gets, whatever the zoom.

# _mimic_json <python args…> — run the python on stdin against the mimic file
# ($G_FILE), once the file is non-empty AND parses. The bare version (python3
# straight on the file) crashed building ex01's 11-mimic beat: a mimic_drop's
# read-back (mimic_ids, at the TOP of mimic_drop, to snapshot the equipment
# list) died with `json.decoder.JSONDecodeError: Expecting value: line 1
# column 1 (char 0)` — the file was 0 bytes for an instant. Seen twice, at
# two different points (content GESTURE-FINDINGS "Build beats (C)"): on the
# very FIRST drop into a freshly-emptied file (before the mimic editor's own
# EMPTY_DOC skeleton had landed on disk), and several drops in (a later
# save's truncate-then-write racing the read). An uncaught Python exception
# under a beat's `set -euo pipefail` kills the beat instead of returning a
# failure `g_err` could report, so the READ is retried, not the crash caught.
# Every verb built on it — mimic_ids, mimic_eq_el, mimic_drop, mimic_bind(_at),
# mimic_pipe(_direct) — inherits the tolerance.
_mimic_json() {
  local f=$G_FILE i
  [[ $f == /* ]] || f=$PROJ/$f
  for ((i = 0; i < 40; i++)); do
    [[ -s $f ]] && python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$f" 2>/dev/null && break
    sleep 0.15
  done
  # Still 0 bytes: nothing written yet, which the editor reads as the empty
  # document (EMPTY_DOC), so hand the python that instead of crashing it.
  if [[ ! -s $f ]]; then
    local empty rc; empty=$(mktemp)
    printf '{"canvas":{"width":960,"height":540},"equipment":[],"pipes":[]}\n' >"$empty"
    python3 - "$empty" "$@"; rc=$?
    rm -f "$empty"; return $rc
  fi
  python3 - "$f" "$@"
}
mimic_ids() { _mimic_json <<'PY'
import json, sys
print(" ".join(e["id"] for e in json.load(open(sys.argv[1])).get("equipment", [])))
PY
}
mimic_eq_el() {
  local i
  i=$(_mimic_json "$1" <<'PY'
import json, sys
ids = [e["id"] for e in json.load(open(sys.argv[1])).get("equipment", [])]
print(ids.index(sys.argv[2]) if sys.argv[2] in ids else -1)
PY
)
  printf 'doc.querySelectorAll(".canvas > .eq")[%d]' "$i"
}
# _mimic_pt <x> <y> — window coordinates of a file-canvas point.
_mimic_pt() {
  local b bx by bw bh v cw
  b=$(el_box 'doc.querySelector(".canvas")') || return 1
  read -r bx by bw bh v <<<"$b"
  cw=$(js 'doc.querySelector(".canvas").offsetWidth')
  awk -v bx="$bx" -v by="$by" -v bw="$bw" -v cw="$cw" -v x="$1" -v y="$2" 'BEGIN{k=bw/cw; printf "%d %d\n", bx + x*k, by + y*k}'
}
mimic_tool() { click_el "[...doc.querySelectorAll('.tools button')].find(b => b.textContent.trim() === $(_q "$1"))" || { g_err "no tool $1"; return 1; }; }

# mimic_drop <Component> <x> <y> [id] — arm the palette tile, click the
# canvas at file coordinates x,y (the drop snaps to the grid). With [id],
# rename the new instance in the inspector's id field.
mimic_drop() {
  local comp=$1 x=$2 y=$3 id=${4:-} before new
  G_WHAT="drop $comp"
  before=$(mimic_ids)
  click_el "[...doc.querySelectorAll('aside button.item')].find(b => b.title === $(_q "Place a $comp"))" \
    || { g_err "no palette tile for $comp"; return 1; }
  g_click $(_mimic_pt "$x" "$y") 1.5
  g_save
  new=$(comm -13 <(tr ' ' '\n' <<<"$before" | sort) <(mimic_ids | tr ' ' '\n' | sort) | head -1)
  [[ -n $new ]] || { g_err "no new $comp in $G_FILE"; return 1; }
  mimic_tool Select >/dev/null 2>&1 || true
  if [[ -n $id && $id != "$new" ]]; then
    click_el "$(mimic_eq_el "$new")" || return 1
    click_el '[...doc.querySelectorAll("input.nx-input")].find(i => i.value === '"$(_q "$new")"')' || { g_err "no id field for $new"; return 1; }
    g_key ctrl+a; g_type "$id"; g_key Return; sleep 1
    new=$id
  fi
  g_save
  _mimic_json "$new" "$comp" <<'PY' || { g_err "$G_FILE has no $comp '$new'"; return 1; }
import json, sys
eq = {e["id"]: e for e in json.load(open(sys.argv[1]))["equipment"]}
sys.exit(0 if sys.argv[2] in eq and eq[sys.argv[2]]["component"] == sys.argv[3] else 1)
PY
  G_LAST_ID=$new
}

# mimic_bind <id> <prop> <tag> — select the instance, then the inspector's
# empty bind row: prop, tag, Enter (the row commits once both are filled).
mimic_bind() {
  local id=$1 prop=$2 tag=$3
  G_WHAT="bind $id.$prop"
  click_el "$(mimic_eq_el "$id")" || { g_err "no equipment $id"; return 1; }
  click_el 'doc.querySelector("input[aria-label=\"New bound prop\"]")' || { g_err "no bind row for $id"; return 1; }
  g_key ctrl+a; g_type "$prop"
  click_el 'doc.querySelector("input[aria-label=\"New tag name\"]")' || return 1
  g_key ctrl+a; g_type "$tag"; g_key Return; sleep 1
  g_save
  _mimic_json "$id" "$prop" "$tag" <<'PY' || { g_err "$id.bind.$prop is not $tag in $G_FILE"; return 1; }
import json, sys
eq = {e["id"]: e for e in json.load(open(sys.argv[1]))["equipment"]}
sys.exit(0 if eq.get(sys.argv[2], {}).get("bind", {}).get(sys.argv[3]) == sys.argv[4] else 1)
PY
}

# mimic_port_el <id.port> — that instance's port dot (only drawn while the
# + Pipe tool is armed, or in the ports editor).
mimic_port_el() {
  local id=${1%.*} port=${1##*.}
  printf '(() => { const eq = %s; if (!eq) return null; const r = eq.getBoundingClientRect(); const pad = 12; return [...doc.querySelectorAll("circle.port")].find(c => { if (!(c.querySelector("title")?.textContent || "").startsWith(%s + " ·")) return false; const q = c.getBoundingClientRect(), x = q.left + q.width / 2, y = q.top + q.height / 2; return x >= r.left - pad && x <= r.right + pad && y >= r.top - pad && y <= r.bottom + pad; }) ?? null; })()' \
    "$(mimic_eq_el "$id")" "$(_q "$port")"
}

# mimic_pipe <from id.port> <to id.port> — a pipe anchored at both ports.
#
# NOT the obvious gesture. The documented one (+ Pipe, click port, click
# port, Enter) never writes anything in 0.11.1: finishing a draft with an
# anchored end throws "DataCloneError: … could not be cloned" in the
# webview's postMessage (the anchor is a Svelte $state proxy), the op is
# lost, and the dashed draft stays on the canvas even after switching back
# to Select (GESTURE-FINDINGS, Mimic). A FLOATING pipe does commit, and an
# end dragged onto a port attaches — so: measure both port dots (they are
# only drawn while + Pipe is armed), draw a two-click floating pipe between
# them, Enter, then drag each end onto its port.
mimic_pipe() {
  local from=$1 to=$2 pa pb ax ay bx by n0 h
  G_WHAT="pipe $from → $to"
  n0=$(js 'doc.querySelectorAll("path.hit").length')
  mimic_tool "+ Pipe" || return 1
  wait_js "$(mimic_port_el "$from")" 3 || { g_err "no port dot $from"; g_key Escape; return 1; }
  pa=$(el_at "$(mimic_port_el "$from")") && pb=$(el_at "$(mimic_port_el "$to")") \
    || { g_err "no port dot $to"; g_key Escape; return 1; }
  read -r ax ay <<<"$pa"; read -r bx by <<<"$pb"
  # two points on the line between the ports, clear of both port snaps
  g_click $((ax + (bx - ax) * 3 / 10)) $((ay + (by - ay) * 3 / 10))
  g_click $((ax + (bx - ax) * 7 / 10)) $((ay + (by - ay) * 7 / 10))
  g_key Return; sleep 1
  wait_js "doc.querySelectorAll('path.hit').length > $n0" 5 || { g_err "the floating pipe did not commit"; g_key Escape; return 1; }
  mimic_tool Select || return 1
  h="[...doc.querySelectorAll('path.hit')].at(-1)"
  click_el "$h" || return 1
  g_drag $(el_at '[...doc.querySelectorAll(".pipe-handles circle.vtx, .pipe-handles circle.anchor")][0]') $pa
  sleep 1
  click_el "$h" || return 1
  g_drag $(el_at '[...doc.querySelectorAll(".pipe-handles circle.vtx, .pipe-handles circle.anchor")].at(-1)') $pb
  sleep 1
  # G_REROUTE=1: the inspector's Re-route (orthogonal). Off by default: in
  # 0.11.1 it treats the two END instances as non-obstacles, so a route from
  # a tank's side port can run straight through the tank (GESTURE-FINDINGS).
  if [[ ${G_REROUTE:-} == 1 ]]; then click_el "$h" && click_button "Re-route"; sleep 1; fi
  g_save
  _mimic_json "${from%.*}" "${from##*.}" "${to%.*}" "${to##*.}" <<'PY2' || { g_err "no pipe $from → $to in $G_FILE"; return 1; }
import json, sys
fe, fp, te, tp = sys.argv[2:6]
for p in json.load(open(sys.argv[1])).get("pipes", []):
    f, t = p.get("from", {}), p.get("to", {})
    if isinstance(f, dict) and isinstance(t, dict) and (f.get("equip"), f.get("port"), t.get("equip"), t.get("port")) == (fe, fp, te, tp):
        sys.exit(0)
sys.exit(1)
PY2
}

# mimic_pipe_direct <from id.port> <to id.port> — the DOCUMENTED gesture
# (+ Pipe, click port, click port, Enter). Kept so the self-test notices the
# day the DataCloneError is fixed; beats use mimic_pipe until then. Cleans up
# after itself (Esc drops the stuck draft) when it fails.
mimic_pipe_direct() {
  local from=$1 to=$2
  G_WHAT="direct pipe $from → $to"
  mimic_tool "+ Pipe" || return 1
  wait_js "$(mimic_port_el "$from")" 3 || { g_err "no port dot $from"; g_key Escape; return 1; }
  click_el "$(mimic_port_el "$from")" || return 1
  click_el "$(mimic_port_el "$to")" || { g_err "no port dot $to"; g_key Escape; g_key Escape; return 1; }
  g_key Return; sleep 1.5
  if js_true 'doc.querySelector("path.draft")'; then
    g_key Escape; g_key Escape
    g_err "Enter left the draft on the canvas and wrote nothing (webview: DataCloneError in postMessage)"
    return 1
  fi
  g_save
  _mimic_json "${from%.*}" "${from##*.}" "${to%.*}" "${to##*.}" <<'PY2' || { g_err "no pipe $from → $to in $G_FILE"; return 1; }
import json, sys
fe, fp, te, tp = sys.argv[2:6]
for p in json.load(open(sys.argv[1])).get("pipes", []):
    f, t = p.get("from", {}), p.get("to", {})
    if isinstance(f, dict) and isinstance(t, dict) and (f.get("equip"), f.get("port"), t.get("equip"), t.get("port")) == (fe, fp, te, tp):
        sys.exit(0)
sys.exit(1)
PY2
}

# ── Component ports ─────────────────────────────────────────────────────────
# "Nautilus: Edit Component Ports…" opens the COMPONENT PREVIEW PANE
# (componentPreview.ts; webview PreviewApp.svelte + PortsPanel.svelte) beside
# the active editor — the sidecar "Component Editor" these verbs drove first
# is gone (#409). The pane renders the component, draws its ports over the
# render as <circle class="port" data-id="<name>"> in `.stage svg.ports`, and
# lists them in the ports panel: one `.row[data-kind=port]` per port (name
# input, x/y readout, exit-direction <select>, ✕) and "+ Add port". The dots
# take the pointer only in Ports mode (the header's "ports on/off" toggle).
#
# A built-in (Pump, Tank, …) renders from the kit with the kit's default
# ports until the FIRST edit writes them all, plus the edit, to
# {Name}.component.json next to the project's mimic: right after opening
# there is no sidecar at all. The host writes the sidecar itself (a
# WorkspaceEdit, saved since no tab shows the file), so each verb's READ
# polls the file a beat after the gesture.
#
# The pane opens BESIDE the mimic editor, and the two webviews are the same
# size and the same extension: every cdp question these verbs ask is sent to
# the pane by its content (WEBVIEW_HAS, cdp.js), not to the largest webview.
# WEBVIEW_HAS is local to each verb; G_COMP and G_FILE (the sidecar) are not,
# so a diagram verb after these needs ed_open_diagram again first.
_COMP_PANE='header [data-kind=ports-toggle]'
_COMP_ROWS='doc.querySelectorAll(".row[data-kind=port]")'
_COMP_DOTS='doc.querySelectorAll(".stage svg.ports circle.port")'

# _comp_sidecar — the open component's (G_COMP) sidecar, once one exists.
_comp_sidecar() { find "$PROJ" -name "$G_COMP.component.json" -not -path '*/node_modules/*' 2>/dev/null | head -1; }

# _comp_wait_dir <port> <dir|""> — poll (10 s) until the sidecar's <port>
# has that exit direction ("" = none).
_comp_wait_dir() {
  local i f
  for ((i = 0; i < 40; i++)); do
    f=$(_comp_sidecar)
    [[ -n $f ]] && python3 - "$f" "$1" "$2" <<'PY' 2>/dev/null && return 0
import json, sys
ps = {p["name"]: p for p in json.load(open(sys.argv[1])).get("ports") or []}
sys.exit(0 if sys.argv[2] in ps and (ps[sys.argv[2]].get("dir") or "") == sys.argv[3] else 1)
PY
    sleep 0.25
  done
  return 1
}

# _comp_ports_mode — the header toggle on (Ports mode), if it is not already.
_comp_ports_mode() {
  js_true 'doc.querySelector("header [data-kind=ports-toggle].on")' && return 0
  click_el "doc.querySelector('$_COMP_PANE')" || return 1
  wait_js 'doc.querySelector("header [data-kind=ports-toggle].on")' 3 || { g_err "Ports mode did not turn on"; return 1; }
}

# _comp_measure — what the pane shows, as one JSON object, in WINDOW pixels:
# the render's box (svg.ports), each named part of the drawing (the first
# [data-part] of each name, as hmi's partRect measures it), each port dot's
# centre, and each port's explicit exit direction from the panel ("" = auto).
_comp_measure() {
  local box names dots dirs pnames prects
  box=$(el_box 'doc.querySelector(".stage svg.ports")') || { g_err "no ports overlay on the pane's render"; return 1; }
  names=$(js "[...$_COMP_DOTS].map(c => c.dataset.id)")
  dots=$(cdp rects "$_COMP_DOTS" 2>/dev/null) || true
  dirs=$(js "Object.fromEntries([...$_COMP_ROWS].map(r => [r.dataset.id, r.querySelector('select')?.value ?? '']))")
  pnames=$(js '[...new Set([...doc.querySelectorAll(".stage .box [data-part]")].map(e => e.getAttribute("data-part")))]')
  prects=$(cdp rects "$pnames.map(n => doc.querySelector('.stage .box [data-part=\"' + n + '\"]'))" 2>/dev/null) || true
  python3 - "$box" "$names" "$dots" "$dirs" "$pnames" "$prects" <<'PY'
import json, sys
box, names, dots, dirs, pnames, prects = sys.argv[1:7]
rect = lambda l: [float(v) for v in l.split()[:4]]
centre = lambda r: [r[0] + r[2] / 2, r[1] + r[3] / 2]
names, pnames = json.loads(names), json.loads(pnames)
dots = [centre(rect(l)) for l in dots.splitlines() if l.strip()]
prects = [rect(l) for l in prects.splitlines() if l.strip()]
print(json.dumps({"box": rect(box), "parts": dict(zip(pnames, prects)), "dots": dict(zip(names, dots)), "dirs": json.loads(dirs)}))
PY
}

# component_edit_ports <Component> — "Nautilus: Edit Component Ports…",
# pick the component: the preview pane opens on it, its ports drawn on the
# render and listed in the panel (G_COMP names it for the verbs below).
# READ: with a sidecar on disk, the pane shows exactly its ports; without
# one, the pane says it shows the kit's defaults, and opening wrote nothing.
component_edit_ports() {
  local comp=$1 shown
  local -x WEBVIEW_HAS=$_COMP_PANE
  G_WHAT="edit ports of $comp"
  vs_cmd "Nautilus: Edit Component Ports" 2
  g_type "$comp"; sleep 0.8; g_key Return
  wait_js "doc.querySelector('header .title')?.textContent.trim() === $(_q "$comp") && doc.querySelector('.stage svg.ports') && $_COMP_DOTS.length === $_COMP_ROWS.length" 15 \
    || { g_err "the component preview pane did not open on $comp"; return 1; }
  G_COMP=$comp
  G_FILE=$(_comp_sidecar)
  shown=$(js "[...$_COMP_ROWS].map(r => r.dataset.id)")
  if [[ -n $G_FILE ]]; then
    python3 - "$G_FILE" "$shown" <<'PY' >"$HOME/.g-why" || { g_err "$(cat "$HOME/.g-why")"; return 1; }
import json, sys
own = [p["name"] for p in json.load(open(sys.argv[1])).get("ports") or []]
shown = json.loads(sys.argv[2])
if own != shown: print(f"the pane shows ports {shown}, the sidecar has {own}"); sys.exit(1)
PY
  else
    js_true '[...doc.querySelectorAll(".ports-panel .note")].some(n => /default ports/.test(n.textContent))' \
      || { g_err "no $comp.component.json, yet the pane does not say it shows the kit's default ports (ports: $shown)"; return 1; }
    sleep 1
    [[ -z $(_comp_sidecar) ]] || { g_err "opening the pane wrote $comp.component.json before any edit"; return 1; }
  fi
}

# component_add_port <name> — the ports panel's "+ Add port" (a new port at
# a free slot on the outline, auto-named), then its name field: type, Enter.
# READ: the sidecar (created by this first edit, for a built-in) has every
# port the pane showed before, in order, plus <name>, and nothing else.
component_add_port() {
  local name=$1 before n0 i
  local -x WEBVIEW_HAS=$_COMP_PANE
  G_WHAT="port $name"
  [[ -n ${G_COMP:-} ]] || { g_err "no component preview pane open (component_edit_ports first)"; return 1; }
  before=$(js "[...$_COMP_ROWS].map(r => r.dataset.id)")
  n0=$(js "$_COMP_ROWS.length")
  click_button "+ Add port" || return 1
  wait_js "$_COMP_ROWS.length > $n0" 5 || { g_err "no new port row"; return 1; }
  click_el "[...doc.querySelectorAll('.row[data-kind=port] input.name')].pop()" || return 1
  g_key ctrl+a; g_type "$name"; g_key Return; sleep 1
  g_save
  for i in 1 2 3 4 5 6 7 8 9 10; do
    G_FILE=$(_comp_sidecar)
    [[ -n $G_FILE ]] && python3 - "$G_FILE" "$before" "$name" <<'PY' >"$HOME/.g-why" && return 0
import json, sys
after = [p.get("name") for p in json.load(open(sys.argv[1])).get("ports") or []]
before, name = json.loads(sys.argv[2]), sys.argv[3]
if after != before + [name]: print(f"the sidecar's ports are {after}, not {before + [name]}"); sys.exit(1)
PY
    [[ -n $G_FILE ]] || echo "no $G_COMP.component.json was written" >"$HOME/.g-why"
    sleep 1
  done
  g_err "$(cat "$HOME/.g-why")"
}

# component_set_port_dir <name> <left|right|up|down|auto> — the port row's
# exit-direction <select> (the direction a pipe leaves the port; "auto"
# clears it back to what the port's position implies). Focused from the
# row's name field with Tab, then stepped with Up/Down: a closed <select>
# takes the arrows without opening its popup (as _sfc_pick does). Every
# step is a save; the verb waits for each to land before the next key.
# READ: the sidecar's port has that `dir` (none for auto), the same x/y/part.
component_set_port_dir() {
  local name=$1 dir=$2 want row cur idx before i
  local -x WEBVIEW_HAS=$_COMP_PANE
  G_WHAT="dir of port $name → $dir"
  [[ -n ${G_COMP:-} ]] || { g_err "no component preview pane open (component_edit_ports first)"; return 1; }
  [[ $dir == auto ]] && want= || want=$dir
  row="[...$_COMP_ROWS].find(r => r.dataset.id === $(_q "$name"))"
  js_true "$row" || { g_err "no port row $name"; return 1; }
  before=$(cat "$(_comp_sidecar)" 2>/dev/null || echo '{}')
  click_el "$row.querySelector('input.name')" || return 1
  g_key Tab; g_key Tab
  wait_js "doc.activeElement === $row.querySelector('select')" 3 || { g_err "Tab did not reach port $name's direction select"; return 1; }
  read -r cur idx <<<"$(js "(() => { const s = $row.querySelector('select'); return s.selectedIndex + ' ' + [...s.options].map(o => o.value).indexOf($(_q "$want")); })()" | tr -d '"')"
  (( idx >= 0 )) || { g_err "no direction '$dir' in the select"; return 1; }
  # Each step is an edit the pane saves (the whole ports list): wait for the
  # sidecar to show it before the next key, so the steps reach the file one
  # at a time, in order, as a person stepping through the list would see them.
  while (( cur != idx )); do
    if (( cur < idx )); then g_key Down; ((cur++)); else g_key Up; ((cur--)); fi
    _comp_wait_dir "$name" "$(js "$row.querySelector('select').value" | tr -d '"')" \
      || { g_err "step $cur of port $name's direction select did not reach the sidecar"; return 1; }
  done
  g_save
  for i in 1 2 3 4 5 6 7 8 9 10; do
    G_FILE=$(_comp_sidecar)
    [[ -n $G_FILE ]] && python3 - "$G_FILE" "$before" "$name" "$want" <<'PY' >"$HOME/.g-why" && return 0
import json, sys
after = {p["name"]: p for p in json.load(open(sys.argv[1])).get("ports") or []}
before = {p["name"]: p for p in json.loads(sys.argv[2]).get("ports") or []}
name, want = sys.argv[3], sys.argv[4] or None
if name not in after: print(f"port {name} is not in the sidecar"); sys.exit(1)
if after[name].get("dir") != want: print(f"port {name}'s dir is {after[name].get('dir', 'absent')}, not {want or 'absent'}"); sys.exit(1)
if name in before:
    moved = [k for k in ("x", "y", "part") if before[name].get(k) != after[name].get(k)]
    if moved: print(f"setting the dir also changed port {name}'s {', '.join(moved)}"); sys.exit(1)
PY
    [[ -n $G_FILE ]] || echo "no $G_COMP.component.json was written" >"$HOME/.g-why"
    sleep 1
  done
  g_err "$(cat "$HOME/.g-why")"
}

# component_move_port <name> <dx> <dy> — in the preview pane (after
# component_edit_ports), Ports mode on, drag port <name>'s dot <dx>,<dy>
# WINDOW pixels. PreviewApp.svelte: pointerdown on the dot captures the
# pointer; the move tracks it as a fraction of the part of the drawing under
# it (dropPort: the smallest [data-part] there, which the port then names
# as its `part`), or of the whole box off every part, clamped to [0, 1];
# the release commits the whole port list (movePort keeps everything else
# the port carries, an explicit `dir` included — #130).
# READ, from the saved sidecar and the pane's own measurements: the port,
# resolved through the frame it names (its part, or the box), sits where the
# drag let go (clamped into that frame); a named part is under the drop
# point, and a part-less port was dropped on no part; every other port is
# exactly its saved record (or, before any sidecar, where its dot was with
# the same dir); an explicit `dir` survived.
component_move_port() {
  local name=$1 dx=$2 dy=$3 dot m0 m1 p px py i before
  local -x WEBVIEW_HAS=$_COMP_PANE
  G_WHAT="move port $name by $dx,$dy"
  [[ -n ${G_COMP:-} ]] || { g_err "no component preview pane open (component_edit_ports first)"; return 1; }
  dot="[...$_COMP_DOTS].find(c => c.dataset.id === $(_q "$name"))"
  js_true "$dot" || { g_err "no port dot $name"; return 1; }
  _comp_ports_mode || return 1
  m0=$(_comp_measure) || return 1
  before=$(cat "$(_comp_sidecar)" 2>/dev/null || echo '{}')
  p=$(el_at "$dot") || { g_err "port $name is not on screen"; return 1; }
  read -r px py <<<"$p"
  g_drag "$px" "$py" $((px + dx)) $((py + dy))
  sleep 1
  g_save
  for i in 1 2 3 4 5 6; do
    G_FILE=$(_comp_sidecar)
    m1=$(_comp_measure) || return 1
    [[ -n $G_FILE ]] && python3 - "$G_FILE" "$m0" "$m1" "$name" $((px + dx)) $((py + dy)) "$before" <<'PY' >"$HOME/.g-why" && return 0
import json, sys
after = {p["name"]: p for p in json.load(open(sys.argv[1])).get("ports") or []}
m0, m1 = json.loads(sys.argv[2]), json.loads(sys.argv[3])
name, drop = sys.argv[4], (float(sys.argv[5]), float(sys.argv[6]))
saved = {p["name"]: p for p in json.loads(sys.argv[7]).get("ports") or []}
TOL, SLOP = 4.0, 12.0   # window px: rounding + the drag's last step; the part hit's slop
if set(after) != set(m0["dots"]):
    print(f"the drag changed which ports there are: {sorted(m0['dots'])} → {sorted(after)}"); sys.exit(1)
def frame(p):
    if p.get("part"):
        if p["part"] not in m1["parts"]: print(f"port {p['name']} names part {p['part']!r}, which the render does not have"); sys.exit(1)
        return m1["parts"][p["part"]]
    return m1["box"]
def at(p):
    f = frame(p); return (f[0] + p["x"] * f[2], f[1] + p["y"] * f[3])
inside = lambda f, q, s: f[0] - s <= q[0] <= f[0] + f[2] + s and f[1] - s <= q[1] <= f[1] + f[3] + s
p1 = after[name]; f = frame(p1)
want = (min(max(drop[0], f[0]), f[0] + f[2]), min(max(drop[1], f[1]), f[1] + f[3]))
got = at(p1)
if abs(got[0] - want[0]) > TOL or abs(got[1] - want[1]) > TOL:
    print(f"port {name} ({p1}) lands at {got[0]:.0f},{got[1]:.0f}, not at the drop {want[0]:.0f},{want[1]:.0f}"); sys.exit(1)
if p1.get("part") and not inside(f, drop, SLOP):
    print(f"port {name} anchored to part {p1['part']}, but the drop {drop} is not on it ({f})"); sys.exit(1)
if not p1.get("part"):
    on = [n for n, r in m1["parts"].items() if inside(r, drop, -1)]
    if on: print(f"port {name} was dropped on part {on[0]} but anchors to the box"); sys.exit(1)
for n, q in after.items():
    if n == name: continue
    # With a sidecar before the drag, every other port is exactly the record
    # it was; without one (the kit's defaults on screen), it is where its dot
    # was, with the same dir.
    if saved:
        if q != saved.get(n): print(f"the drag changed port {n} too: {saved.get(n)} → {q}"); sys.exit(1)
        continue
    g, w = at(q), m0["dots"][n]
    if abs(g[0] - w[0]) > TOL or abs(g[1] - w[1]) > TOL:
        print(f"the drag moved port {n} too: {w[0]:.0f},{w[1]:.0f} → {g[0]:.0f},{g[1]:.0f}"); sys.exit(1)
    if (q.get("dir") or "") != m0["dirs"].get(n, ""):
        print(f"the drag changed port {n}'s dir: {m0['dirs'].get(n) or 'auto'} → {q.get('dir') or 'auto'}"); sys.exit(1)
d0 = m0["dirs"].get(name, "")
if d0 and p1.get("dir") != d0:
    print(f"the move dropped port {name}'s dir \"{d0}\" (now {p1.get('dir', 'absent')}): {p1}"); sys.exit(1)
PY
    [[ -n $G_FILE ]] || echo "no $G_COMP.component.json was written" >"$HOME/.g-why"
    sleep 1
  done
  g_err "$(cat "$HOME/.g-why")"
}

# ── Ladder: series, branch and polarity edits ───────────────────────────────
# Proven building ex01-lift-station's p101start/p101req rungs (06-ld; the
# content repo's GESTURE-FINDINGS "Build beats (C)"). Same conventions as the
# Ladder verbs above: SAVE-then-READ, `g_err` on a miss, `_LD_JS`/ld_node_el.

# ld_select_node <rung> <kind> <tag> [nth] — click the node's own hit target
# (no retag, no assertion beyond "it selected").
ld_select_node() {
  local rung=$1 kind=$2 tag=$3 nth=${4:--1}
  click_el "$(ld_node_el "$rung" "$kind" "$tag" "$nth")" || { g_err "no $kind $tag on $rung"; return 1; }
}

# ld_add_contact_after <rung> <after-kind> <after-tag> <new-tag> [nc] —
# select the existing node, then the palette's contact button: it inserts
# in series RIGHT AFTER the selection, in whatever series that node is
# already part of (top-level, or inside a branch leg — ladderLayout.ts's
# path/elPath addressing is the same either way, so the palette doesn't
# care which). Confirmed against LadderView.svelte's paletteClick/insert
# addressing, 2026-09-25 (GESTURE-FINDINGS "Build beats (C)").
ld_add_contact_after() {
  local rung=$1 akind=$2 atag=$3 tag=$4 nc=${5:-} nth=${6:--1} n0
  G_WHAT="contact $tag after $akind $atag on $rung"
  n0=$(ld_count "$rung" contact _)
  ld_select_node "$rung" "$akind" "$atag" || return 1
  ld_palette "$([[ $nc == nc ]] && echo '⊣/⊢' || echo '⊣ ⊢')" || return 1
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > $n0; })()" || return 1
  dclick_el "$(ld_node_el "$rung" contact _ "$nth")" || { g_err "no placeholder (nth=$nth) to retag after $akind $atag"; return 1; }
  float_edit "$tag" || return 1
  ld_wait "$(ld_node_el "$rung" contact "$tag")" || return 1
}

# ld_wrap_branch <rung> <kind> <tag> — select the node, press B: LadderView's
# wrapBranch turns that ONE element into leg 1 of a fresh 2-leg OR, leg 2 a
# placeholder "_" contact (edit.go opWrapBranch / LadderView.svelte "b" key).
ld_wrap_branch() {
  local rung=$1 kind=$2 tag=$3
  G_WHAT="wrap $kind $tag on $rung into a branch"
  ld_select_node "$rung" "$kind" "$tag" || return 1
  g_key b
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > 0; })()" || return 1
  ld_assert_rung "$rung" "\\[ *$tag *\\| *_ *\\]"
}

# _ld_leg_spot <rung> — the ONE `g.spot` whose op is "leg" for <rung>: the
# rendered "+ leg" hotspot (LadderView.svelte's `{#each lay.spots as s}`,
# `<g class="spot" data-spot='{"rung":...,"spot":{"op":"leg",...}}'>`).
# Since #91 a branch is its own element (g.branch > g.leg > g.node) and its
# spot names it (data-branch="branch:<rung>:<path>"); this still takes the
# rung's first leg spot, as every rung this file builds has ONE branch.
_ld_leg_spot() {
  printf '[...doc.querySelectorAll("g.spot")].find(g => { try { const d = JSON.parse(g.dataset.spot); return d.rung === %s && d.spot?.op === "leg"; } catch { return false; } })' "$(_q "$1")"
}

# ld_add_leg <rung> — the rung's (single) branch's "add leg" hotspot: a
# third (or Nth) leg, placeholder "_" contact, same shape as any other
# placeholder (edit.go addLeg: `Legs = append(Legs, [{contact "_"}])`).
ld_add_leg() {
  local rung=$1 n0
  G_WHAT="add leg to the branch on $rung"
  n0=$(ld_count "$rung" contact _)
  click_el "$(_ld_leg_spot "$rung")" || { g_err "no add-leg hotspot on $rung"; return 1; }
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > $n0; })()" || return 1
}

# ld_branch_el <rung> [path] — a branch's own wrapper (#91):
# <g class="branch" data-kind="branch" data-id="branch:<rung>:<path>">,
# its legs <g class="leg"> inside it, their elements inside those. No path:
# the rung's first (outermost, leftmost) branch.
ld_branch_el() {
  if [[ -n ${2:-} ]]; then printf 'doc.querySelector(%s)' "$(_q "[data-kind=\"branch\"][data-id=\"branch:$1:$2\"]")"
  else printf 'doc.querySelector(%s)' "$(_q "[data-kind=\"branch\"][data-rung=\"$1\"]")"; fi
}

# ld_or_select <rung> <tag> <tag> [tag…] — the one-step multi-leg OR (#91,
# gesture finding 50): click the first contact, Ctrl-click the others (one
# series), press O — ONE wrapOr makes them a branch with a leg each,
# `a b c` → `[ a | b | c ]`. Read back in the file and in the DOM: one
# g.branch with that many g.leg, each holding its contact.
ld_or_select() {
  local rung=$1 first=$2 t legs; shift 2
  G_WHAT="OR $first $* on $rung"
  legs=$(( $# + 1 ))
  ld_select_node "$rung" contact "$first" || return 1
  for t in "$@"; do
    local p; p=$(el_at "$(ld_node_el "$rung" contact "$t")") || { g_err "no contact $t on $rung"; return 1; }
    g_move $p; _g_focus; xdotool keydown ctrl; sleep 0.1; xdotool click 1; sleep 0.1; xdotool keyup ctrl; sleep 0.4
  done
  wait_js "(() => { $_LD_JS return rung($(_q "$rung"))?.querySelectorAll('g.node.selected').length === $legs; })()" 3 \
    || { g_err "Ctrl-click did not select $legs contacts on $rung"; return 1; }
  g_key o
  ld_wait "(() => { const g = $(ld_branch_el "$rung"); return !!g && g.querySelectorAll(':scope > g.leg').length === $legs; })()" || return 1
  local re="\\[ *$first"
  for t in "$@"; do re+=" *\\| *$t"; done
  ld_assert_rung "$rung" "$re *\\]"
}

# ld_branch_or_leg <rung> [path] — click the branch's own rails (its
# wrapper's hit area, left of every leg), press O: one more OR leg, a `_`
# placeholder (#91). Read back: the wrapper's g.leg count grew by one.
ld_branch_or_leg() {
  local rung=$1 path=${2:-} el n0 p
  G_WHAT="O on the branch ${path:-first} of $rung"
  el=$(ld_branch_el "$rung" "$path")
  n0=$(js "($el)?.querySelectorAll(':scope > g.leg').length ?? 0")
  [[ $n0 -gt 0 ]] || { g_err "no branch ${path:-at all} on $rung"; return 1; }
  # 4 layout units in from the box's left edge: the strip outside the left
  # rail that no leg element covers. A branch that is already selected (as
  # ld_or_select leaves it) draws a ✕ per leg in that same strip (#655),
  # and a click on one deletes that leg (#691: legs 3 → 2 → 3, and O looked
  # like it did nothing). So aim down the strip for a point the hit test
  # gives to this branch's own rails or OR tab: not a ✕, not an overlay.
  # g_reveal looks at the box's centre, so a strip under the zoom controls
  # (bottom left) passes it: then wheel the rung up, clear of them, and look
  # again (#2034).
  g_reveal "($el).querySelector('rect.branch-hit')" || true
  local i vx vy
  for i in 1 2 3 4; do
    p=$(cdp point "(() => {
    const g = ($el), r = g?.querySelector('rect.branch-hit'); if (!r) return null;
    const b = r.getBoundingClientRect(), x = b.left + b.width * (4 / r.width.baseVal.value);
    for (const fy of [0.5, 0.42, 0.58, 0.34, 0.66, 0.26, 0.74, 0.18, 0.82]) {
      const y = b.top + b.height * fy;
      if (y < 0 || y > win.innerHeight) continue;
      const hit = doc.elementFromPoint(x, y);
      if (hit && !hit.closest('.leg-del') && hit.closest('.branch-hit, .branch-tab')?.parentElement === g) return { x, y };
    }
    return null;
  })()") && break
    read -r vx vy <<<"$(cdp vp)"
    xdotool mousemove --window "$WIN" "$vx" "$vy"; xdotool click 5; sleep 0.5
  done
  [[ -n $p ]] || { g_err "no clear point on the rails of branch ${path:-first} of $rung"; return 1; }
  g_click $p
  wait_js "($el)?.classList.contains('selected')" 3 || { g_err "clicking its rails did not select the branch"; return 1; }
  g_key o
  ld_wait "(($el)?.querySelectorAll(':scope > g.leg').length ?? 0) > $n0" || return 1
  ld_assert_rung "$rung" "\\| *_ *\\]"
}

# ld_toggle_nc <rung> <kind> <tag> — select the node, press N: flips Neg in
# place (edit.go opToggleNeg / LadderView.svelte "n" key) — the polarity
# equivalent of B for branch-wrap, for a contact/fn already placed (a
# branch-leg placeholder, notably, has no NC palette button at creation).
ld_toggle_nc() {
  local rung=$1 kind=$2 tag=$3
  G_WHAT="toggle NC on $kind $tag ($rung)"
  ld_select_node "$rung" "$kind" "$tag" || return 1
  g_key n
  sleep 0.6
  ld_assert_rung "$rung" "/$tag\\b"
}

# ld_retag_fb_args <rung> <inst> <new args string> — double-click the FB's
# ARGS body (not its instance-name header — that's ld_rename_block's
# target) and retype the whole args string. The float editor takes the
# same select-all/type/Enter shape as every other retag; the args field
# accepts named `Pin := value` / `Pin => tag` pairs typed in one go
# (lang/ld: named-call syntax, unvalidated at the text layer — confirmed
# 2026-09-25).
# ld_retag_placeholder <rung> <kind> <new tag> — dclick the newest "_" of
# <kind> and retype it (the private _ld_retag, exposed
# for a placeholder that ld_wrap_branch/ld_add_leg left behind with no
# dedicated verb of its own — a branch's leg-2/leg-3 contact).
ld_retag_placeholder() { _ld_retag "$1" "$2" "$3"; }

# ld_delete_node <rung> <kind> <tag> — select it, Delete (the diagram's own
# hint: "…· Del · drag to move", LadderView.svelte's FB title). Used here
# to remove the "( _ )" coil "+ rung" leaves behind on a rung whose real
# ending is a bare FB call (p101start/p102start — motor.ld's MotorStarter
# terminates the rung with its own output pins, no separate coil).
ld_delete_node() {
  local rung=$1 kind=$2 tag=$3 n0
  G_WHAT="delete $kind $tag on $rung"
  n0=$(ld_count "$rung" "$kind" "$tag")
  ld_select_node "$rung" "$kind" "$tag" || return 1
  g_key Delete
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === $(_q "$kind") && operand(g) === $(_q "$tag")).length < $n0; })()" || return 1
}

# ld_op_trunc <tag> [n=12] — LadderView.svelte's own `trunc(s, n=12)`:
# `t.slice(0, ceil(n/2)-1) + "…" + t.slice(-floor(n/2))` for any string over
# n chars. Contact/coil operand text (`.operand`, LadderView.svelte:877/890)
# renders through this — so a tag over 12 chars (P101_SealFail,
# P101_Permissive, every P10x_* fault/permissive tag in this fixture) never
# appears verbatim in the DOM, and an EXACT-match wait (_ld_retag/ld_add_contact/ld_add_coil above, proven only against the
# self-test's shorter tags) times out even though the SAVED FILE is correct — found
# building this beat (GESTURE-FINDINGS "Build beats (C)").
ld_op_trunc() {
  local s=$1 n=${2:-12} len=${#1}
  if (( len <= n )); then printf '%s' "$s"; return; fi
  local head=$(( (n + 1) / 2 - 1 )) tail=$(( n / 2 ))
  printf '%s…%s' "${s:0:head}" "${s: -$tail}"
}

# _ld_retag_c <rung> <kind> <new tag> — _ld_retag, but its confirmation
# accepts EITHER the full tag or its truncated rendering.
_ld_retag_c() {
  local rung=$1 kind=$2 tag=$3 short
  short=$(ld_op_trunc "$tag")
  dclick_el "$(ld_node_el "$rung" "$kind" _)" || { g_err "no placeholder $kind in rung $rung"; return 1; }
  float_edit "$tag" || return 1
  ld_wait "($(ld_node_el "$rung" "$kind" "$tag")) || ($(ld_node_el "$rung" "$kind" "$short"))"
}

# ld_add_contact_c <rung> <tag> [nc] — ld_add_contact, tolerant version.
ld_add_contact_c() {
  local rung=$1 tag=$2 nc=${3:-} n0
  G_WHAT="contact $tag on $rung"
  n0=$(ld_count "$rung" contact _)
  ld_select_rung "$rung" || return 1
  ld_palette "$([[ $nc == nc ]] && echo '⊣/⊢' || echo '⊣ ⊢')" || return 1
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'contact' && operand(g) === '_').length > $n0; })()" || return 1
  _ld_retag_c "$rung" contact "$tag" || return 1
  ld_assert_rung "$rung" "$([[ $nc == nc ]] && echo "/$tag\\b" || echo "(^|[ [|])$tag\\b")"
}

# ld_add_coil_c <rung> <tag> [set|reset] — ld_add_coil, tolerant version.
ld_add_coil_c() {
  local rung=$1 tag=$2 mode=${3:-} n0 i
  G_WHAT="coil $tag on $rung"
  n0=$(ld_count "$rung" coil _)
  if (( n0 == 0 )); then
    ld_select_rung "$rung" || return 1
    case $mode in set) ld_palette "(S)" ;; reset) ld_palette "(R)" ;; *) ld_palette "( )" ;; esac || return 1
    ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'coil' && operand(g) === '_').length > 0; })()" || return 1
  elif [[ -n $mode ]]; then
    click_el "$(ld_node_el "$rung" coil _)" || return 1
    for ((i = 0; i < $([[ $mode == set ]] && echo 1 || echo 2); i++)); do g_key m; sleep 0.8; done
  fi
  _ld_retag_c "$rung" coil "$tag" || return 1
  case $mode in
    set) ld_assert_rung "$rung" "\\( *S +$tag *\\)" ;;
    reset) ld_assert_rung "$rung" "\\( *R +$tag *\\)" ;;
    *) ld_assert_rung "$rung" "\\( *$tag *\\)" ;;
  esac
}

ld_retag_fb_args() {
  local rung=$1 inst=$2 args=$3
  G_WHAT="retag $inst's args on $rung"
  dclick_el "$(ld_node_el "$rung" fb "$inst")?.closest('g.node')?.querySelector('text.fbargs, text.args, tspan.fbargs')" \
    || { g_err "no args body on $inst ($rung) to double-click"; return 1; }
  float_edit "$args" || return 1
  ld_wait "$(ld_node_el "$rung" fb "$inst")" || return 1
  ld_assert_rung "$rung" "$(printf '%s' "${args%%,*}" | sed 's/[][\\.*^$()|+?{}]/\\&/g')"
}

# ld_edit_fb_args <rung> <inst> <new args text> — double-click the FB's node
# to open the args editor (GESTURE-FINDINGS #16: dblclick on an FB edits its
# arguments), type the new args, commit. ld_retag_fb_args, above, aims at the
# args text itself and asserts less; both are kept because beats use both.
ld_edit_fb_args() {
  local rung=$1 inst=$2 args=$3
  G_WHAT="edit args of $inst on $rung"
  dclick_el "$(ld_node_el "$rung" fb "$inst")" || { g_err "no FB $inst on $rung"; return 1; }
  float_edit "$args" || return 1
  sleep 0.5
  ld_assert_rung "$rung" "$inst *: *[A-Za-z_]+ *\\( *$(printf '%s' "$args" | sed 's/[][\.*^$()|+?{}]/\\&/g')"
}

# ── Ladder: Studio 5000 habits (the logix-shaped build's verbs) ─────────────
# Lifted from tools/rig/builds/logix-shaped/build.sh (its lx_* verbs) once
# the gestures they probe existed: edge contacts (#212/#213), a block's pins
# (#214), rung copy (#217), the declare offer's type (#219), and the
# variables panel's instances and Escape (#220). Same contract as the verbs
# above: save, then read the file back.

# ld_delete_rung <rung> — click the rung's name (selects the whole rung),
# Del.
ld_delete_rung() {
  local rung=$1
  G_WHAT="delete rung $rung"
  ld_select_rung "$rung" || return 1
  g_key Delete
  ld_wait "!($(ld_rung_el "$rung"))" || return 1
  g_save
  ! grep -Eq "^ *RUNG +$rung\\b" "$PROJ/$G_FILE" || { g_err "RUNG $rung is still in $G_FILE"; return 1; }
}

# ld_rung_comment <rung> <text> — double-click the rung's "(* … *)" slot,
# type the comment.
ld_rung_comment() {
  local rung=$1 text=$2
  G_WHAT="comment on $rung"
  dclick_el "doc.querySelector('tspan.rungcomment[data-id=\"rungcomment:$rung\"]')" || { g_err "no comment slot on $rung"; return 1; }
  float_edit "$text" || return 1
  assert_file_contains "$G_FILE" "^ *RUNG +$rung *\\(\\* *$(sed 's/[][\\.*^$()|+?{}]/\\&/g' <<<"$text") *\\*\\)"
}

# _ld_vars_open — the diagram bar's "vars" button (the variables panel).
_ld_vars_open() {
  js_true 'doc.querySelector(".addrow")' && return 0
  click_button vars || return 1
  wait_js 'doc.querySelector(".addrow")' 4 || { g_err "the variables panel did not open"; return 1; }
}
# _ld_vars_close — Escape (vscode-iec newer than 0.13.2), else a click on
# the bar (any click outside the panel closes it).
_ld_vars_close() {
  js_true 'doc.querySelector(".addrow")' || return 0
  g_key Escape
  wait_js '!doc.querySelector(".addrow")' 2 && return 0
  click_el 'doc.querySelector(".bar")' 0.3 0.5
  wait_js '!doc.querySelector(".addrow")' 3 || { g_err "the variables panel did not close"; return 1; }
}
# _ld_vars_row <name> [pou] — the panel row of a declaration (JS).
_ld_vars_row() {
  printf '[...doc.querySelectorAll(".rows .row")].find(r => r.dataset.id === %s && (%s === "" || r.dataset.pou === %s))' "$(_q "$1")" "$(_q "${2:-}")" "$(_q "${2:-}")"
}

# ld_vars_delete <name> [pou] — the variables panel's × on <name>'s row (a
# FUNCTION_BLOCK's, with [pou]).
ld_vars_delete() {
  local name=$1 pou=${2:-} row
  G_WHAT="delete the declaration of $name"
  _ld_vars_open || return 1
  row=$(_ld_vars_row "$name" "$pou")
  click_el "($row)?.querySelector('button.del')" || { g_err "no $name row in the variables panel"; return 1; }
  wait_js "!($row)" 6 || { g_err "$name is still listed"; return 1; }
  _ld_vars_close || return 1
  g_save
  ! grep -Eq "^ *$name *:" "$PROJ/$G_FILE" || { g_err "$name is still declared in $G_FILE"; return 1; }
}

# ld_vars_declare <name> <type> [section, default VAR_EXTERNAL] [pou] — the
# variables panel's footer row: the scope (a FUNCTION_BLOCK's, when the
# file has more than one), the section badge clicked round to <section>
# (a program: ext / local; a block: in / out / in/out / local), name, type,
# +. In a file whose only POU is a block, its pins are the panel's scope.
ld_vars_declare() {
  local name=$1 type=$2 section=${3:-VAR_EXTERNAL} pou=${4:-} i cur
  G_WHAT="declare $name : $type in ${pou:+$pou }$section"
  _ld_vars_open || return 1
  if [[ -n $pou ]] && js_true 'doc.querySelector(".addrow select.scopesel")'; then
    js "(() => { const s = doc.querySelector('.addrow select.scopesel'); const i = [...s.options].findIndex(o => o.textContent.trim() === $(_q "$pou")); if (i < 0) return false; s.selectedIndex = i; s.dispatchEvent(new Event('change', { bubbles: true })); return true; })()" >/dev/null
  fi
  for ((i = 0; i < 6; i++)); do
    cur=$(js 'doc.querySelector(".addrow button.badge")?.dataset.section ?? (doc.querySelector(".addrow button.badge")?.textContent.trim() === "local" ? "VAR" : "VAR_EXTERNAL")' | tr -d '"')
    [[ $cur == "$section" ]] && break
    click_el 'doc.querySelector(".addrow button.badge")' || return 1
  done
  [[ $cur == "$section" ]] || { g_err "the panel's section badge never reached $section (at $cur)"; return 1; }
  click_el 'doc.querySelector(".addrow input.nx-input.grow")' || return 1
  g_key ctrl+a; g_type "$name"
  click_el 'doc.querySelector(".addrow .typefield input")' || return 1
  g_key ctrl+a; g_type "$type"
  g_key Escape   # dismiss the type suggestions (the first Escape stops there)
  click_el 'doc.querySelector(".addrow button.add")' || return 1
  wait_js "$(_ld_vars_row "$name" "$pou")" 6 || { g_err "$name never appeared in the panel"; return 1; }
  _ld_vars_close || return 1
  assert_file_contains "$G_FILE" "^ *$name *: *$type *;"
}

# ld_vars_rename <old> <new> [pou] — double-click the name in the variables
# panel, type the new one: the declaration and every reference follow (a
# block's pin: its callers' named bindings in the file too).
ld_vars_rename() {
  local old=$1 new=$2 pou=${3:-}
  G_WHAT="rename $old to $new"
  _ld_vars_open || return 1
  dclick_el "($(_ld_vars_row "$old" "$pou"))?.querySelector('.name')" || { g_err "no $old row in the variables panel"; return 1; }
  float_edit "$new" || return 1
  wait_js "$(_ld_vars_row "$new" "$pou")" 6 || { g_err "$new never appeared in the panel"; return 1; }
  _ld_vars_close || return 1
  assert_file_contains "$G_FILE" "^ *$new *: *[A-Za-z_]+ *;" || return 1
  if grep -Eq "(^|[^A-Za-z0-9_.#])$old([^A-Za-z0-9_]|$)" <(sed 's/(\*.*\*)//g; s://.*$::' "$PROJ/$G_FILE" | grep -v '^ *RUNG'); then
    g_err "$old is still referenced after the rename"; return 1
  fi
}

# ld_vars_lists_instance <inst> [type] — is the block instance a rung
# declares by its call listed in the variables panel (read-only, `inst :
# TYPE`)? Leaves the panel open for the row's PNG.
ld_vars_lists_instance() {
  local inst=$1 type=${2:-} row
  _ld_vars_open || return 1
  row="[...doc.querySelectorAll('.rows .row')].find(r => r.dataset.id === $(_q "$inst") && r.dataset.section === 'instance')"
  js_true "$row" || { g_err "the variables panel ($(js 'doc.querySelectorAll(".rows .row").length') rows) does not list instance $inst"; return 1; }
  [[ -z $type ]] || js_true "($row).querySelector('.type')?.textContent.includes($(_q "$type"))" || { g_err "$inst is not listed as $type"; return 1; }
}

# ld_vars_escape_closes — Escape closes the open variables panel.
ld_vars_escape_closes() {
  _ld_vars_open || return 1
  g_key Escape; sleep 0.6
  js_true '!doc.querySelector(".addrow")' && return 0
  click_el 'doc.querySelector(".bar")' 0.3 0.5
  g_err "Escape left the variables panel open"; return 1
}

# ld_declare_offer_type <name> <type> [section, default VAR_EXTERNAL] —
# open the amber declare offer and read the type its <section> button
# offers <name>. Leaves the offer open (ld_declare can click it next).
ld_declare_offer_type() {
  local name=$1 type=$2 section=${3:-VAR_EXTERNAL} btn got
  btn="[...doc.querySelectorAll('.declpop button.declbtn')].find(b => b.dataset.name === $(_q "$name") && b.dataset.section === $(_q "$section"))"
  js_true "$btn" || click_el 'doc.querySelector(".palette button.declare")' || { g_err "no declare offer in the palette"; return 1; }
  wait_js "$btn" 3 || { g_err "the declare offer has no $section row for $name"; return 1; }
  got=$(js "($btn).textContent.trim()" | tr -d '"')
  [[ $got == *": $type" ]] || { g_err "the declare offer for $name reads '$got', not ': $type'"; return 1; }
}

# ld_add_edge <rung> <tag> [P|N] — the palette's ⊣P⊢ / ⊣N⊢ (rising /
# falling edge, the ONS habit) appended to the rung, its "_" retagged.
ld_add_edge() {
  local rung=$1 tag=$2 mode=${3:-P} n0
  G_WHAT="$mode edge $tag on $rung"
  n0=$(ld_count "$rung" edge _)
  ld_select_rung "$rung" || return 1
  ld_palette "⊣${mode}⊢" || return 1
  ld_wait "(() => { $_LD_JS return [...(rung($(_q "$rung"))?.querySelectorAll('g.node') ?? [])].filter(g => kind(g) === 'edge' && operand(g) === '_').length > $n0; })()" || return 1
  _ld_retag "$rung" edge "$tag" || return 1
  ld_assert_rung "$rung" "(^|[ [|])[$([[ $mode == N ]] && echo - || echo +)]$tag\\b"
}

# ld_edge_retag <rung> <tag> [P|N] — the Logix ONS habit typed: double-click
# the contact <tag> and type "+tag" (or "-tag"): it becomes an edge contact.
ld_edge_retag() {
  local rung=$1 tag=$2 mode=${3:-P} sign
  sign=$([[ $mode == N ]] && echo - || echo +)
  G_WHAT="$sign$tag on $rung"
  dclick_el "$(ld_node_el "$rung" contact "$tag")" || { g_err "no contact $tag on $rung"; return 1; }
  float_edit "$sign$tag" || return 1
  ld_wait "$(ld_node_el "$rung" edge "$tag")" || return 1
  ld_assert_rung "$rung" "(^|[ [|])[$sign]$tag\\b"
}

# ld_edge_drawn <rung> <tag> — the file has `+tag` / `-tag` on the rung,
# and the diagram draws it: a P / N contact with the tag as its operand.
ld_edge_drawn() {
  local rung=$1 tag=$2
  grep -Eq "(^| |\\[|\\|)[-+]$tag\b" <<<"$(ld_rung_text "$rung")" || { g_err "rung $rung has no +$tag / -$tag in the file"; return 1; }
  js_true "$(ld_node_el "$rung" edge "$tag")" \
    || { g_err "the file has an edge on $tag in $rung; the diagram draws no edge contact for it"; return 1; }
}

# ld_retag <rung> <kind> <old> <new> — double-click the element <old> (a
# contact, edge or coil) and type <new>; its form (NC, edge, coil mode)
# stays.
ld_retag() {
  local rung=$1 kind=$2 old=$3 new=$4
  G_WHAT="retag $old to $new on $rung"
  dclick_el "$(ld_node_el "$rung" "$kind" "$old")" || { g_err "no $kind $old on $rung"; return 1; }
  float_edit "$new" || return 1
  ld_wait "$(ld_node_el "$rung" "$kind" "$new")" || return 1
  ld_assert_rung "$rung" "(^|[ [|/+(-])$new\\b"
}

# ld_copy_rung <rung> [below-rung] [expect-name] — the Studio 5000 habit:
# select the rung (its name), Ctrl+C; select [below-rung] (default <rung>),
# Ctrl+V. A copy lands right below it, named on from <rung> (m1 → m2), its
# block instances renamed the same way. Sets G_RUNG to the new rung's name.
ld_copy_rung() {
  local rung=$1 below=${2:-$1} want=${3:-} n0 new names
  G_WHAT="copy rung $rung below $below"
  n0=$(js 'doc.querySelectorAll("svg.rsvg").length')
  names=$(js "(() => { $_LD_JS return [...doc.querySelectorAll('svg.rsvg')].map(rungName); })()")
  ld_select_rung "$rung" || return 1
  g_key ctrl+c
  ld_select_rung "$below" || return 1
  g_key ctrl+v
  ld_wait "doc.querySelectorAll('svg.rsvg').length > $n0" || { g_err "Ctrl+C / Ctrl+V on rung $rung added no rung"; return 1; }
  new=$(js "(() => { $_LD_JS const all = [...doc.querySelectorAll('svg.rsvg')].map(rungName); return all[all.indexOf($(_q "$below")) + 1]; })()" | tr -d '"')
  if [[ -z $new ]] || grep -q "\"$new\"" <<<"$names"; then g_err "no new rung right below $below (got '$new')"; return 1; fi
  [[ -z $want || $new == "$want" ]] || { g_err "the copy is rung '$new', not '$want'"; return 1; }
  G_RUNG=$new
  g_save
  local src cp
  src=$(ld_rung_text "$rung" | sed -E 's/^ *RUNG +[A-Za-z0-9_]+ *(\(\*.*\*\))? *//')
  cp=$(ld_rung_text "$new" | sed -E 's/^ *RUNG +[A-Za-z0-9_]+ *(\(\*.*\*\))? *//')
  [[ -n $cp ]] || { g_err "rung $new is empty in $G_FILE"; return 1; }
  # Same rung modulo block instance names (renamed on paste).
  [[ $(sed -E 's/[A-Za-z_][A-Za-z0-9_]* *: *([A-Za-z_])/I:\1/g' <<<"$src") == $(sed -E 's/[A-Za-z_][A-Za-z0-9_]* *: *([A-Za-z_])/I:\1/g' <<<"$cp") ]] \
    || { g_err "rung $new is '$cp', not a copy of $rung ('$src')"; return 1; }
}

# ── Mimic: bind at a point ──────────────────────────────────────────────────

# mimic_bind_at <id> <fx> <fy> <prop> <tag> — gestures.sh's mimic_bind, but
# clicking <id>'s own element at an explicit (fx, fy) fraction of ITS
# bounding box instead of the box's center (el_at's default 0.5 0.5).
# Needed for WW101: equipment carries no id in the DOM (GESTURE-FINDINGS
# #6 — the only way to find one is file order), so click_el hit-tests by
# COORDINATE, and WW101 (a Tank, dropped FIRST — earlier in DOM, so
# UNDER everything painted after it) has P101 (a SubmersiblePump, meant
# to sit inside the wet well) dropped at a spot whose bounding box
# contains the Tank's own bounding-box center — confirmed live 2026-09-25
# (GESTURE-FINDINGS "Build beats (C)"): `mimic_bind WW101 levelPct
# LIT101_Level` silently bound P101 instead, no error, because the
# center-point click landed on the pump drawn on top, not the tank
# beneath it. This fixture's own layout (equipment meant to be drawn
# INSIDE a vessel) makes an empty band of the Tank's box a per-instance
# fact, not something click_el's generic center-click can know — hence a
# verb of its own rather than a change to click_el. (0.5, 0.15) — a point
# near the wet well's top, above every pump/float/valve dropped inside it
# — is what this beat's own drop coordinates leave clear; a different
# layout would need different numbers.
mimic_bind_at() {
  local id=$1 fx=$2 fy=$3 prop=$4 tag=$5
  G_WHAT="bind $id.$prop"
  click_el "$(mimic_eq_el "$id")" "$fx" "$fy" || { g_err "no equipment $id at ($fx, $fy)"; return 1; }
  click_el 'doc.querySelector("input[aria-label=\"New bound prop\"]")' || { g_err "no bind row for $id"; return 1; }
  g_key ctrl+a; g_type "$prop"
  click_el 'doc.querySelector("input[aria-label=\"New tag name\"]")' || return 1
  g_key ctrl+a; g_type "$tag"; g_key Return; sleep 1
  g_save
  _mimic_json "$id" "$prop" "$tag" <<'PY' || { g_err "$id.bind.$prop is not $tag in $G_FILE"; return 1; }
import json, sys
eq = {e["id"]: e for e in json.load(open(sys.argv[1]))["equipment"]}
sys.exit(0 if eq.get(sys.argv[2], {}).get("bind", {}).get(sys.argv[3]) == sys.argv[4] else 1)
PY
}

# ── the workbench page: dialogs, notifications, the controller ──────────────
# For what lives in VS Code's own page rather than a diagram webview: the
# custom modal dialog (window.dialogStyle: custom), notification toasts. And
# the controller's API, for beats that assert what a gesture did to it.

# page_el_box <js -> Element, evaluated in the WORKBENCH page> — "x y w h"
# in window coordinates (dpr-scaled, CSD-offset), or fails if absent. For
# the custom dialog / notification toasts, which live in the page itself,
# not a diagram webview.
page_el_box() {
  local fl ft json
  read -r fl ft <<<"$(_g_frame)"
  json=$(cdp page "(() => { const e = ($1); if (!e) return null; const r = e.getBoundingClientRect(); return {x:r.left,y:r.top,w:r.width,h:r.height,dpr:window.devicePixelRatio}; })()") || return 1
  [[ $json != null ]] || return 1
  python3 -c "
import json,sys
d = json.loads(sys.argv[1])
k = d['dpr']
print(round((d['x'])*k) + $fl, round((d['y'])*k) + $ft, round(d['w']*k), round(d['h']*k))
" "$json"
}

# page_click_button <label regex (JS RegExp source, case-sensitive)> —
# find a <button>/<a class=monaco-button> in the workbench page (a custom
# modal, or a notification toast / centre row, whose buttons are
# a.monaco-button) whose trimmed textContent matches, and click its centre.
page_click_button() {
  local label=$1 settle=${2:-1.5} box
  box=$(page_el_box "[...document.querySelectorAll('.monaco-dialog-box button, .monaco-dialog-box a.monaco-button, .notification-list-item button, .notification-list-item a.monaco-button')].find(b => /$label/.test(b.textContent.trim()) && b.getBoundingClientRect().width > 0)") \
    || { g_err "no dialog/notification button matching /$label/"; return 1; }
  local x y w h
  read -r x y w h <<<"$box"
  g_click $((x + w / 2)) $((y + h / 2)) "$settle"
}

# page_text <js -> string, in the workbench page> — trimmed text content,
# for reading a dialog's message or a notification's text back.
page_text() {
  cdp page "(() => { const e = ($1); return e ? e.textContent.trim() : null; })()"
}

# dialog_up — is a custom modal dialog currently on screen (window.dialogStyle: custom)?
dialog_up() { js_true 'false' 2>/dev/null; cdp page 'document.querySelector(".monaco-dialog-box") ? true : false' 2>/dev/null | grep -q true; }

# api_get / api_post — the controller's tag/program/alarm API, at $PORT.
api_get() { curl -sf --max-time 3 "localhost:$PORT$1"; }
api_post() { curl -sf --max-time 3 -X POST "localhost:$PORT$1" -H 'Content-Type: application/json' -d "$2"; }

# px_count <png basename in $OUT_DIR> <x0> <y0> <x1> <y1> <python cond over
# r,g,b> — how many pixels in the box satisfy the condition. For the
# content repo's beats; the smoke checks read the DOM instead (README, "DOM
# first").
px_count() {
  python3 - "$OUT_DIR/$1.png" "$2" "$3" "$4" "$5" "$6" <<'PY'
import sys
from PIL import Image
im = Image.open(sys.argv[1]).convert("RGB"); px = im.load()
x0, y0, x1, y1 = map(int, sys.argv[2:6]); cond = eval("lambda r, g, b: " + sys.argv[6])
print(sum(1 for y in range(y0, min(y1, im.size[1])) for x in range(x0, min(x1, im.size[0])) if cond(*px[x, y])))
PY
}
