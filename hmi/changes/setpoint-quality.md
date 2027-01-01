### Added

- **Setpoint fields show a quality that is not Good**: `WriteNumber`,
  `WriteToggle` and `SetpointGroup` badge a field the way a readout is badged
  (an unconfirmed Sparkplug write is `STALE`, a tag never reported `BAD`). The
  field stays editable. The kit also exports `QualityBadge`. `EquipmentPanel`, `AssetPage`, `LoopFaceplate` and a
  `SetpointGroup` on a `Mimic` pass the frame's quality down.

### Upgrading

- A page of your own that uses `EquipmentPanel`, `AssetPage`, `LoopFaceplate`
  or `SetpointGroup` passes `quality={rt.frame?.quality}` to show the badges.
