---
title: Machine-readable output (--json)
description: The stable JSON that naut check and naut logix diff print, for scripts, CI and other tools.
---

`naut check --json` and `naut logix diff --json` print **one JSON object on
stdout** and nothing else. The exit code is the same as in the text form.

## The stability rule

Both objects carry a `schema` number (currently `1`).

- Within one schema number, changes are additive: new fields may appear, so
  ignore fields you do not know.
- Removing or renaming a field, or changing a field's type, bumps `schema`.
- The contract is the field names, the verdict and severity strings, the kind
  names, `ok`, and the exit codes. Free-text fields (`message`, `fix`,
  `details`, `cause`) are for people; do not parse them.

## naut check --json

```sh
naut check --json .
```

Exit 0 when there are no errors, 1 when there is at least one.

```json
{
  "schema": 1,
  "target": "",
  "files": 1,
  "errors": 1,
  "warnings": 0,
  "infos": 0,
  "diagnostics": [
    {
      "file": "main.st",
      "line": 3,
      "col": 6,
      "severity": "error",
      "id": "st/compile",
      "message": "undeclared identifier \"y\" (declare in VAR_* or VAR_GLOBAL block)"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `file` | Project-relative, forward slashes; `""` when there is none. |
| `line`, `col` | 1-based; `0` when unknown. |
| `severity` | `error`, `warning` or `info`. |
| `id` | The rule's code, for example `st/compile`; `""` while a site has none. |
| `fix` | Present only when there is an obvious fix. |

## naut logix diff --json

```sh
naut logix diff --json controller-export.L5X --project ./my-project
```

It lists **every** item, `SAME` ones included, whether or not you pass `-v`.
The exit codes are the ones in [Checking a round trip](/guides/logix-diff/).

```json
{
  "schema": 1,
  "ok": false,
  "complete": true,
  "summary": {
    "same": 1,
    "equivalent_text": 0,
    "changed": 1,
    "refused": 0,
    "not_carried": 0
  },
  "cause": "",
  "items": [
    {
      "kind": "tag",
      "name": "Main.Count",
      "verdict": "SAME",
      "details": []
    },
    {
      "kind": "routine",
      "name": "Main/Run",
      "verdict": "CHANGED",
      "details": [
        "rung 2 differs"
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `ok` | `true` exactly when the exit code is 0. |
| `complete` | `false` when anything is `REFUSED` or `NOT-CARRIED`: the comparison did not judge everything, so a clean-looking list proves nothing. |
| `summary` | The number of items per verdict. |
| `cause` | Why part of the project could not be rendered; `""` when there is none. |
| `items[].kind` | `controller`, `module`, `task`, `program`, `tag`, `udt`, `udt-member`, `aoi`, `aoi-param`, `routine`, or `task-file`. |
| `items[].verdict` | `SAME`, `EQUIVALENT-TEXT`, `CHANGED`, `REFUSED` or `NOT-CARRIED`. |
| `items[].details` | What differs, one sentence each. Not part of the contract. |
