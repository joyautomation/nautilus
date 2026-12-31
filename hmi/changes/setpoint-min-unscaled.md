### Fixed

- **A setpoint without `scale` wrote a value outside its `min` and `max`**: `<SetpointGroup>`, an asset page and the equipment panel now refuse it and write nothing, as they do for a scaled one.
