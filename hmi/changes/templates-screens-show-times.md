### Added

- **Readings and setpoints take `scale`**, the tag's value per shown unit: an asset page, the equipment panel and `<SetpointGroup>` show the value divided by it and write what is typed times it (`scale: 1000` shows a TIME in seconds). A scaled setpoint refuses a value outside its `min` and `max`. `naut equipment add Valve` and `Motor` use it to show and change `TravelTime` and `StartTime`, from 0.5 s to 600 s. The kit also exports `scaled` and `unscaled`.

### Upgrading

- **A project that already has a Valve or Motor keeps its `asset-types/` files**, so its screens don't change: add the `TravelTime` or `StartTime` rows by hand to get them.
- **An app must be on this kit version to use `scale`.** An older one ignores it: it shows a TIME in milliseconds and writes what is typed as milliseconds (10 typed means 10 ms).
