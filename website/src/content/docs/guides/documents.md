---
title: Documents
description: naut docs makes the I/O list, functional specification and FAT procedure from the project's files; a docs key adds your company's header and an introduction you write.
---

`naut docs io|spec|fat|all` renders three documents from the project's files:
the I/O list, the functional specification and the FAT procedure, as Markdown
(the default) or as one printable HTML page each (`--format html`, then print
to PDF from a browser). Nothing in them is a source: edit the project and
render again.

## A header and an introduction

Add a `docs:` key to `nautilus.yaml`. Every field is optional, and without the
key the documents come out as they always did.

```yaml
docs:
  company: Harbor Works Ltd
  customer: Example Water Co
  number: HW-1042          # printed as HW-1042-IO, -FS, -FAT
  revision: B
  date: 2026-12-16         # as you type it; naut docs never reads the clock
  title: Lift station 3    # replaces the project name in the titles
  intro: docs/intro.md     # a Markdown file in the project
  fat:                     # one document's own values win over the shared ones
    number: HW-1042-TEST   # printed as written
    revision: C
    intro: docs/fat-intro.md
```

`io:`, `spec:` and `fat:` each take `number`, `revision`, `date`, `title` and
`intro`. The header is a short list under the title, then your introduction,
then the generated sections. In the HTML page the running head carries the
document number and revision.

The introduction is a file in the project: no `..`, no link out of it, not
empty. Its headings are moved below the generated `##` sections, and a `#`
line inside a fenced code block is left alone. The HTML page renders
paragraphs, headings, bullet and numbered lists, fenced code, **bold**,
*italic*, `code` and links that start with `http://`, `https://` or `mailto:`.
It does not render tables, images or raw HTML: they print as plain text, and
`naut check` warns with the file and line so a customer never gets a document
with pipes in it. Use a list. The Markdown output keeps your file as written.

An empty value, a misspelt key or a missing file is an error from `naut check`
and `naut docs`, naming the key.

Generated documents are not committed next to the project, so a date in them
is never drift: it is the one you typed.
