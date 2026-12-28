---
title: Styling screens
description: Change fonts, colours and how a symbol is drawn with one file, style.yaml, that an update never writes.
---

The screens `naut` builds from your mimics and plant model can look like
yours without code. Name a style file in the manifest:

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

A component of your own lists its options in the `options` key of its
`{Name}.component.json`, and gets them as one `options` prop.

## What naut check says

- `style/warning`: an unknown option, asset type or equipment, a value of the
  wrong kind or out of limits.
- `style/contrast`: a changed colour is hard to see on the backgrounds.
- `style/look-alike`: two colours that mean different things look alike, or a
  colour that means nothing looks like one that does.

All three can be listed under `check: disable:`.
