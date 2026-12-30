# Unreleased changes

One file per change, `<slug>.md`, so two pull requests never edit the same
lines. Don't add to `CHANGELOG.md`; the release joins these files into it.

A file holds one or more of these headings: Fixed, Added, Changed, Deprecated, Removed, Security, Upgrading. Under each, write the
entries as they should read in the CHANGELOG:

```markdown
### Fixed

- **What was wrong** (#123): what changed and why it matters to the reader.
```

Check: `.github/scripts/changelog-join.mjs --check`. Release (RELEASING.md):
`.github/scripts/changelog-join.mjs hmi '## 0.12.0 — 2027-01-15 (minor: ...)'`.
