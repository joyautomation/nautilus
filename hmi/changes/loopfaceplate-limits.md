### Fixed

- **A loop faceplate wrote a setpoint or output outside its limits**: a typed number past them is now refused and nothing is written. The guard is on only when the panel names the limits and their tags read: `lo` and `hi` for the setpoint, `outLo` and `outHi` for the manual output. A new Loop asset type names all four; in an existing project, naming them in `asset-types/Loop.asset.yaml` turns the guard on.
