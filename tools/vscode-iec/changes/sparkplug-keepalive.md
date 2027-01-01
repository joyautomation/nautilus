### Added

- **Manifest schema: `sparkplug`'s `keepalive`**: the edge node's MQTT
  keepalive (default 30s, 1s to 65535s), so a broker notices a hung
  controller sooner. Needs a naut newer than 0.25.0.

### Changed

- **Behaviour change**: a `sparkplug-host` keepalive under 1s was silently
  off; it is now refused.
