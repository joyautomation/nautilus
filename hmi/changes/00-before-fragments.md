### Fixed

- **A project's copy of `<SetpointGroup>` or of a `<Tank>` with `marks` reads the tags** (`naut hmi copy`): `<Mimic>` hands the live tags to any piece with `items` or `marks`, not only to the two kit names.
- **The equipment panel shows struct members** (`P101.Auto`, `P101.SpeedSP`): the `<Mimic>` click panel and `<SetpointGroup>` looked them up as flat tag names, so a pump's Auto toggle was drawn faded with a dash (hard to read in the light theme, which `naut check` reported) and a member setpoint showed no value.

### Added

- **`<Valve>` takes `fault` and `options`** (`open-as`, `body`, `outline-width`, `show-position`): a fault colours the body, and it draws as before without either. `naut equipment add Valve` is the template that uses them.
- **`<Motor>`**, an electric motor on a drive (`running`, `speedPct`, `fault`; style options `running-as`, `body`, `outline-width`, `show-speed`), for `<Mimic>` too. `naut equipment add Motor` is the template that uses it.
- **Style options**: `setStyle()`, `resolveOptions()` and `globalCss()` read a project's `style.yaml`. `<Pump>` takes an `options` prop (`running-as`, `body`, `outline-width`, `spin`) and draws as before without one; `<Mimic>` hands each piece the values for its `plant:`. The spacing tokens are now multiples of `--space-unit`, with the same values.
- **A camera that the controller lists as off says so**: with `off` in `GET /api/cameras` (`naut run --sim-only`) the camera panel shows the controller's `reason` in place of a picture and asks for none. `Camera` has `off` and `reason`.
- **`TagMeta.instance`** (#1458): the `GET /api/meta` entry of an instance (a tag of a wired type) says what each member entry is (`kind`, `readback`, `event`), so a screen can put a command beside its read-back. Types only (`InstanceMeta`, `InstanceMemberMeta`); nothing in the kit reads it yet.
- **`NautilusFrame.stuck`** (#2098): the controller's tasks that are not scanning now (`task`, `sinceMs`, `late`, `localsMs`), so a screen can show their values as old. 
- **A hung task no longer looks live** (#2098): `<StuckBanner frame={rt.frame} />` says which task is not completing its scan and since when, and goes when the frame stops listing it. Put it at the top of your page; the screens `naut` builds for a project without its own already have it. For a task's locals, `rt.localStatus(task)` gives `ValueText` the `STALE` badge and the values' age (also `localStatus`, `stuckLines`, `clockTime`). The frame does not say which task a local or tag belongs to, so you name the task, and tags are not greyed.
