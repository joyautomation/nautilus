### Added

- **A contactor-started motor, `naut equipment add Motor --kind dol`**: `<Motor>` draws no speed when `speedPct` is not bound, and style values follow a kind to its base (`bases` in `StyleData`): `types: Motor` reaches a `DOLMotor` too, under `types: DOLMotor`. `optionSources()` says `base` for a value from there.
