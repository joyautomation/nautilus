### Fixed

- **Put Controller in Run said "fetch failed" on a slow Run**: the extension
  now waits for the controller (past the 5 minutes it gave up at), and says
  whether it is in Run, why it failed, or that the outcome is unknown. The
  wait can be cancelled.
