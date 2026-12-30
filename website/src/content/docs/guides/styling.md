---
title: Styling screens
description: Change fonts, colours and how a symbol is drawn with one file, style.yaml, that an update never writes.
---

The screens `naut` builds from your mimics and plant model can look like
yours without code.

*New after v0.24: v0.24 and earlier releases have no `style.yaml`.*

Name a style file in the manifest:

```yaml
style: style.yaml
```

```yaml
# style.yaml
global:
  font: system
  accent: { dark: "#4aa3ff", light: "#1f5fae" }
types:
  Pump: { outline-width: 2, running-as: state colour }
equipment:
  P101: { body: s1 }
```

A value applies to the whole project (`global`), to every piece of one asset
type (`types`), or to one piece by its plant id (`equipment`). The most
specific wins, option by option. A piece of equipment with no `plant:` in its
drawing takes the `global` values only.

An asset type that is a kind of another names it with `base:`, and takes its
look: `types: Motor` reaches a contactor-started motor (`DOLMotor`) too, and
`types: DOLMotor` wins over it. The order, option by option, is `global`, then
`types` for the base, then `types` for the piece's own type, then `equipment`.
A base is one level, and it needs no asset type file of its own.

## Colours

A colour is a role name, which follows dark and light by itself (`s1`, `s2`,
`muted`, `edge`, `surface-2`, …), or a pair:
`{ dark: "#4aa3ff", light: "#1f5fae" }`.

The colours that carry meaning (`good`, `warning`, `serious`, `critical`) are
set for the whole project only, under `global`.

## The whole project

| Key | Values |
|---|---|
| `font`, `number-font` | `house`, `system`, or a font file in the project (`fonts/Inter.woff2`; a web address is refused) |
| `text-size` | 100 to 130 (%) |
| `spacing` | 80 to 140 (%) |
| `corners` | 0 to 16 (px) |
| `accent`, `outline`, `background` | a colour; the buttons follow the accent |
| `good`, `warning`, `serious`, `critical` | a colour |

## The Pump

| Key | Values |
|---|---|
| `running-as` | `solid` or `state colour` |
| `body` | the colour of a stopped pump (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `spin` | `true` or `false`: whether the impeller turns |

## The Valve

| Key | Values |
|---|---|
| `open-as` | `solid` or `state colour` (ISA-101 look) |
| `body` | the colour of a closed valve (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `show-position` | `true` or `false`: whether the percentage is written under it |

## The Motor

| Key | Values |
|---|---|
| `running-as` | `solid` or `state colour` (ISA-101 look) |
| `body` | the colour of a stopped motor (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `show-speed` | `true` or `false`: whether the speed is written in it |

## The Conveyor

| Key | Values |
|---|---|
| `running-as` | `solid` or `state colour` (ISA-101 look) |
| `body` | the colour of a stopped belt, and of the chutes and pulleys (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `show-direction` | `true` or `false`: whether the belt has its arrow |

## The Tank

| Key | Values |
|---|---|
| `body` | the colour of the shell (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `show-scale` | `true` or `false`: whether the 0 to 100 scale is drawn beside it |

## The Loop

| Key | Values |
|---|---|
| `body` | the colour of the bubble (ISA-101 look) |
| `outline-width` | 1 to 6 |
| `show-setpoint` | `true` or `false`: whether the setpoint is written in it |

`body` and `outline-width` under `global` apply to the pump, the valve, the motor,
the tank, the conveyor and the loop, and `running-as` to the pump, the motor and the conveyor.

A component of your own lists its options in the `options` key of its
`{Name}.component.json`, and gets them as one `options` prop.

## A new option

To let people change something the Pump doesn't offer, copy it into the project and add the
option there:

```sh
naut hmi copy Pump MyPump
```

Any kit symbol can be copied (`Tank`, `Valve`, `Gauge`, …), with options of its own or none.

The copy has the Pump's drawing, ports, options and example states. Every asset type and drawing
that used `Pump` now uses `MyPump`, and the values in `style.yaml` carry over. **naut no longer
updates a copy.** It never writes over a file of yours, and lists what it rewrote.

In VS Code, **Ask for another option…** in the Style section does the copy, asks what you want to
change and opens the request in your AI chat.

`naut check` draws each of your own components at both ends of each option, in each of its
example states, and names an option that changes nothing (`style/dead-option`). It compares the
page's markup, so a change drawn only on a `<canvas>` looks like none; list the rule under
`check: disable:` then.

## In the mimic editor

The VS Code mimic editor draws each symbol with these values, from `style.yaml` as it is in the
editor, saved or not. Select a symbol and use **Style** in the inspector to change what it offers,
for this one or for every one of its asset type. A symbol has to be linked to plant equipment
first; the section offers the link. Each row says where its value comes from, and **reset** takes
it out of the file.

A change is written into `style.yaml`, keeping your comments, and saved unless the file already had
unsaved changes. Undo it in `style.yaml`: Ctrl+Z in the mimic editor undoes only the drawing.

A colour option in your own component's list may give its `default` as one `#rrggbb`. A value in
`style.yaml` is still a role or a `{dark, light}` pair.

The extension asks `naut hmi style --json` for what it draws with (asset types, your components'
option lists, fonts).

## The style page

**nautilus: Open Style Page**, or **Whole project…** in the Style section, shows the
whole-project options beside the symbols that take options, in each state, dark and light. A change
is written to `style.yaml` as it is in the editor. The page also lists what `naut check` says about
the saved file.

## What naut check says

- `style/warning`: an unknown option, asset type or equipment, a value of the
  wrong kind or out of limits.
- `style/contrast`: a changed colour is hard to see on the backgrounds.
- `style/look-alike`: two colours that mean different things look alike, or a
  colour that means nothing looks like one that does.
- `style/dead-option`: an option of your own component changes nothing (needs a browser).

All four can be listed under `check: disable:`.
