### Fixed

- **A loop faceplate wrote a setpoint or output outside its range**: a typed number past the limits is now refused and nothing is written. The setpoint is held to the loop's `lo` and `hi` only when the panel names them and their tags read. The output is held to the `outLo` and `outHi` tags, or 0 to 100 without them.

### Upgrading

- A project keeps its own `asset-types/Loop.asset.yaml`. Add `outLo: "{tag}.OutMin"` and `outHi: "{tag}.OutMax"` under `loop:`, or a loop whose output limits are not 0 to 100 refuses manual values the block would take.
