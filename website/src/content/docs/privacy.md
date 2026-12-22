---
title: Privacy
description: What this site and the browser playground collect, and what they never send.
---

nautilus is open source, and this site is a documentation site. It collects
two things, and nothing else.

## Visit statistics

The documentation pages and the [playground](/playground/) page load Google
Analytics (the same property as [joyautomation.com](https://joyautomation.com)),
which counts visits per page. The interactive-tutorial pages and the workbench
inside the playground's frame do not load it. Block `googletagmanager.com` if
you would rather none of it did.

## JavaScript errors, to a server we run

When a page or the [playground](/playground/) throws an uncaught JavaScript
error, or the playground's engine fails to start or stops, your browser sends
a short report to our own error-monitoring server
at `errors.joyautomation.com` (GlitchTip), so we hear about breakage before
you have to tell us. No third party receives it. Known crawlers (search and
AI bots, by name) send nothing.

**A report contains:**

- the error's type and the first line of its message (at most 200 characters,
  long quoted strings replaced);
- the stack: function names, line and column numbers, and the script's path;
- the address of the page **without** its query string or `#` fragment, so the
  path only (a saved playground project's id is replaced too);
- your browser and operating system name and version;
- the site's build, and whether the error came from the docs or the playground;
- for the playground's engine, which of three things happened: it failed to
  start, it stopped, or its screen builder failed. When it stopped, the report
  keeps the cause only when Go's runtime wrote it (an index out of range, say),
  never a message that could name something in your project. A link that names
  no project, or one that cannot be loaded, is never reported: what you typed
  stays yours.

**A report never contains:**

- your IP address: your browser does not send one in the report, and the
  server is set to scrub the address it sees the report come from;
- your projects, code, tag values, or anything you typed or pasted in the
  playground. A `#project=` share link carries the whole project in the
  address's `#fragment`; the fragment is removed before anything is sent, so it
  never leaves your browser. The Share button saves the project on this site
  under a share id (`/playground/p/<id>`); a report names that page as
  `/playground/p/:id`, never the id;
- cookies, the page you came from, or any identifier for you;
- what was on the page, or what you clicked, or console output: the
  usual "breadcrumbs" trail is switched off;
- performance traces, session recordings or counts of your visits.

Reports are kept for 30 days, then deleted. The code that decides what is sent
is [`website/src/errors/`](https://github.com/joyautomation/nautilus/tree/main/website/src/errors)
in the repository, with tests that fail if a report ever carries more.

The playground itself runs entirely in your browser. Nothing you build in it
leaves the browser unless you press Share, which saves the project on this site
so a link can open it.

## The `naut` command line

`naut` and the controllers it builds send no telemetry and no error reports
of their own. `naut report` makes a
problem report on your machine, with your project's names replaced, and
sends nothing: you read it, then send it yourself, as a GitHub issue or by
e-mail. See [Report a problem](/guides/problem-reports/).
