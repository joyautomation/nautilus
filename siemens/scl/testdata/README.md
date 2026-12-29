# Real TIA exports

`tia-v21.tar.gz` holds, for every block of every golden in
`siemens/writer/testdata`, the source TIA Portal V21 was given and the XML it
exported (`<fixture>/<block>.scl|.db|.udt` and `<block>.xml`). Captured
2026-12-29 UTC through tiad on tia1: each golden imported into a new scratch
project, compiled (software only, no CPU contact) and exported with
`export {blocks: "xml"}`. TIA's own `Main` [OB1] is left out.

- `hand/` is not a golden. `naut_Wash` is a hand edit of a demo program,
  `naut_HandForms` holds the forms people type and the writer does not, and
  `naut_HandOdd` holds forms the reader refuses (a region, a multilingual
  comment, direct addresses, a jump).
- `arrays/naut_Main.scl` is the golden with `#i := 1;` for `#i := 5;`. The
  golden itself does not compile since #1440: TIA follows the constant 5 into
  the index of `b[-2..2]`, past the check that returns before it.
- `times` compiled here for the first time (0 errors, 0 warnings; #1802).

What the exports showed, beyond the elements in `xml.go`:

- An instance DB's export holds no start value of its function block.
- TIA reads a source without a byte order mark as Windows-1252, so a comment's
  `±` comes back as `Â±`. (The writer refuses such characters in a STRING.)
- A direct address becomes a made-up tag, `Tag__639341276309460003`.
- Compile messages count the code's lines from the one BEGIN stands on.

## When a golden changes

`TestGoldensAreCaptured` fails for a golden that is new or not the source in
the archive. Either capture it (import, compile and export it through tiad,
add both files, pack the archive again), or, when no TIA is at hand, add it to
`notCaptured` in `scl_test.go` with the reason. Its source is still read by
the test, and the older pair stays in the archive.
