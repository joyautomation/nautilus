### Added

- **Readings and setpoints take `scale`**, the tag's value per shown unit: an asset page, the equipment panel and `<SetpointGroup>` show the value divided by it and write what is typed times it (`scale: 1000` shows a TIME in seconds). `naut equipment add Valve` and `Motor` use it to show and change `TravelTime` and `StartTime`.
