### Fixed

- **A loop faceplate wrote a setpoint or output outside its range**: a typed number past the limits is now refused and nothing is written. The output is held to 0 to 100. The setpoint is held to the loop's `lo` and `hi` only when the panel names them and their tags read; name them to get the guard.
