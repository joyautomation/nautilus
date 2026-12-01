---
title: Report a problem
description: naut report makes a problem report you read before you send it. It replaces your project's names, hosts, users and addresses with placeholders, shows the result, writes it to a file, and sends nothing itself.
---

When `naut` or a controller does the wrong thing, `naut report` makes a
report you can send us. It runs on your machine and makes no network
connection. You read the report, then you choose how to send it.

## Make a report

Run it in the project directory. Name the command that failed after it,
and pipe in its output if you have it:

```sh
naut siemens deploy 2>&1 | naut report siemens deploy
```

Without a pipe, `naut report` on its own works too. You can also give it
a file of error lines with `naut report --stdin-errors < errors.txt`.

It shows the report, writes it to `nautilus-report-<date>.md`, and prints
two ways to send it:

```text
Wrote nautilus-report-2026-12-01.md. Send it one of two ways:
  GitHub issue (PUBLIC: anyone can read it; attach nautilus-report-2026-12-01.md for the rest):
    https://github.com/joyautomation/nautilus/issues/new?template=problem_report.yml&…
  E-mail (private): contact@joyautomation.com, with nautilus-report-2026-12-01.md attached.
```

- `naut report --open` opens the prefilled GitHub issue in your browser.
  GitHub issues are public.
- `naut report --mailto` starts an e-mail in your mail program. Attach
  the file to it. Use this route if you have no GitHub account, or if the
  report must not be public.

## What a report holds

| Part | What it keeps |
|---|---|
| Versions | `naut`, Go, the OS and architecture, the distribution's id and version number (`ubuntu 24.04`). Any other distribution is `other`. |
| Command | The command's words and its flags' names (`naut siemens deploy --target`), never a flag's value or a path. |
| `naut check` | Counts by severity. For each finding: its severity, its rule code, the kind of file (`.st`, `nautilus.yaml`), the line, and the message with names replaced. Never the file's name. |
| Refusals | From the audit journal in the project directory, the last 7 days: counts by action, result and class. Never who, what, or from where. A journal kept outside the project is not read. |
| Recent errors | The last 20 lines you piped in, however long the output, each with names replaced, at most 200 characters. |

## What is replaced

Before anything is shown, every name `naut report` can find is replaced
with a placeholder such as `<tag1>`, `<program2>` or `<host>`. A name
keeps its placeholder throughout one report, so you can still see that
two lines are about the same tag. It finds names in these places:

- every YAML file in the project, through symbolic links, skipping only
  `.git` and `node_modules`: the manifest, tag, alarm and wiring files,
  virtual devices, the plant, test files. A YAML file that does not load
  is read line by line instead.
- every value in the project's JSON drawings (screens, scenes, kinds,
  components) but colours and looks, and every key in them that looks
  like a name (`P101`, `West Station`).
  Other JSON files give the values of their `id`, `name` and `label`
  keys; npm's and TypeScript's own files are not read.
- the names of the project's own folders, except the ones every project
  has (`tags`, `programs`, `screens`, …), and the folders of every file a
  YAML value names.
- every name the sources declare: programs, function blocks, functions,
  types, variables, struct members, enumeration values, SFC steps and
  transitions.
- the machine's host name, your login, your full name, and the folders
  the project sits in.
- the arguments and flag values of the command you name. Only naut's own
  command words are kept (`naut siemens deploy`); anything else you gave
  it is replaced.

Only YAML, JSON and program sources are read. A file over 32 MB is
skipped, and `naut report` says so: read that report with extra care.

It also replaces addresses, host names, paths, URLs, e-mail addresses,
MAC addresses, serial-like numbers and quoted text. Any word that
nautilus and its libraries do not use themselves becomes `<word>`.

It errs toward replacing too much. A tag called `Mixer` makes the word
"mixer" a placeholder everywhere in the report. Two-letter names (a pin
called `IN`) are left alone, so that ordinary words like "in" stay
readable.

On a terminal, each replaced span is shown in reverse video. **Read the
report before you send it.** The scrubbing is careful, but it is not
perfect: a name made of ordinary words that no file declares can pass.
If you find one, edit the file before you send it, and tell us. Each
miss we hear about becomes a test.

## Flags

Give `naut report`'s own flags before the command that failed: in
`naut report --open siemens deploy`, `--open` is the report's, while in
`naut report siemens deploy --open` it is taken as a flag of
`siemens deploy`.

| Flag | Meaning |
|---|---|
| `--project <dir>` | The project directory (default `.`). |
| `-m <file>` | The manifest, when it is not `nautilus.yaml`. |
| `--out <file>` | Where to write the report. It never writes over a file that is not an earlier report, and a name of your own is never put in the links. |
| `--stdin-errors` | Read error lines from standard input. A file or a pipe is read without it; a terminal is not. |
| `--open` | Open the prefilled GitHub issue (public). |
| `--mailto` | Start an e-mail to `contact@joyautomation.com` (private). |
