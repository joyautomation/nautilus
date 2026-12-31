### Fixed

- **A loop faceplate wrote a setpoint or output outside its range**: a typed number past the limits is now refused and nothing is written. The setpoint is held to the loop's `lo` and `hi` (0 to 100 when the panel names none), the output to 0 to 100.
