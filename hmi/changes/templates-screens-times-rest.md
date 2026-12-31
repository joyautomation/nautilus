### Added

- **`naut equipment add Conveyor` and `Pump --kind peristaltic`, `vfd` and `pd` show and change `StartTime`** on their screens, in seconds, from 0.5 s to 600 s, as `Valve` and `Motor` do.

### Upgrading

- **A project that already has one of these keeps its `asset-types/` file**, so its screens don't change: add the two `StartTime` rows by hand to get them.
