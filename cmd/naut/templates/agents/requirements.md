## Requirements (`requirements.yaml`)

`requirements.yaml` lists what the system must do, one numbered statement
each, as the control narrative numbers them. The manifest names it:
`requirements: requirements.yaml`. Tests cite requirements by ID, and
`naut check` reports any requirement that no test covers.

```yaml
requirements:
  - { id: R4, title: Low suction, kind: interlock, doc: "Narrative rev B §4",
      text: "Low suction pressure stops the pumps in Auto." }
  - id: R4.1
    title: Low suction trip
    text: If PT-101 is below LowSuctionSP for 5 s, every pump in Auto stops and LowSuctionAlm latches.
    tags: [PT101, LowSuctionSP, LowSuctionAlm]
  - { id: R8, title: Beacon, kind: alarm, text: "The beacon is on while any alarm is latched.",
      verify: fat, how: "Trip low suction at the panel and watch the beacon light." }
```

- Use the narrative's IDs exactly (`R4`, `R4.1`), with at most two levels.
  `R4.1` needs `R4` in the file. Never renumber or reuse an ID. A
  requirement that is removed stays, as `{ id: R10, dropped: "<why>" }`.
- Copy the statement into `text:` and say where it came from in `doc:`.
  Mark one you could not read for certain `unverified: true`.
- `tags:` and `alarms:` name the tags and alarms the requirement is about.
  They only refer: a setpoint's value stays in its tag's `init:`, and an
  alarm's limit stays in `alarms:`.
- Cite requirements by starting the test's name with their IDs, separated
  by spaces, with nothing stuck to an ID. Cite leaf requirements, never a
  heading that has children:

  ```yaml
  tests:
    - name: R4.1 low suction for 5 s stops the Auto pumps
    - name: R4.2 R9 recovery waits 30 s, the alarm waits for a reset
  ```

- Every requirement needs a test that cites it (REQ005), unless it gives
  `verify: fat` and `how:`, the hand check at FAT. If no test can be
  written for one, silence the warning with
  `allow: { REQ005: "<reason>" }`.
- A test whose name only starts like an ID (`R1 relay picks up`) must be
  renamed. Its first word would cite a requirement.
- Run `naut check` until it reports no REQ error and no REQ005.

- `naut docs io|spec|fat|all` makes the I/O list, functional specification and
  FAT procedure from the project's files. To give them a header and a hand-
  written introduction, add a `docs:` key to nautilus.yaml: `company`,
  `customer`, `number`, `revision`, `date`, `title`, `intro: <markdown file in
  the project>`, and per document `io:`, `spec:`, `fat:` with their own
  `number`, `revision`, `date`, `title`, `intro`. Never put a date in a
  document by other means: type it in `docs:`. `naut check` warns of tables,
  images and raw HTML in an introduction, which the HTML document cannot
  render; write lists instead.
