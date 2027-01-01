### Fixed

- **Put Controller in Run said "fetch failed" on a slow Run**: the extension
  now waits for the controller (past the 5 minutes it gave up at), and says
  whether it is in Run, still being put in Run, or why it failed.
