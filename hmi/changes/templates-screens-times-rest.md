### Added

- **`naut equipment add Pump --kind peristaltic`, `vfd` and `pd` show and change `StartTime`** on their screens, in seconds, from 0.5 s to 600 s, as `Valve` and `Motor` do. `StartTime` also times a loss of run feedback while running, so raising it delays that trip too.
- **`Conveyor`'s screen shows `StartTime`** in seconds. It is read-only there: it is also the belt-stall trip delay.

### Upgrading

- **A project that already has one of these keeps its `asset-types/` file**, so its screens don't change: add the `StartTime` rows by hand to get them.
