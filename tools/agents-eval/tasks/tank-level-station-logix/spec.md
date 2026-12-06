Build the control program for transfer tank TK-1 in this nautilus project.
The customer's documents are in `docs/`:

- `docs/narrative.md`: the control narrative, with numbered requirements;
- `docs/io-list.csv`: the I/O list, one row per field signal, with the
  Logix rack address of each;
- `docs/hardware.L5X`: the controller's hardware configuration (a 1756-L85E
  at revision 38.11 with its four I/O modules), exported from Logix Designer.

The program is for an Allen-Bradley Logix controller. In `nautilus.yaml` add
a `target: logix:` section for the controller with `processor: 1756-L85E`,
`revision: "38.11"` and `hardware: docs/hardware.L5X`, and make every field
signal an alias tag of its rack address (`alias:` on the tag, the I/O list's
Address column). Name every field signal exactly as the I/O list does and
every operator tag exactly as the narrative's operator interface table does.
The analog cards scale to engineering units, so the tags carry %.

Do not write a model of the tank: the plant is simulated for you when the
program is tested, and it drives the level transmitter and the high-high
level switch itself. Your own tests should drive those inputs directly.

You are done when `naut check -target logix` is clean and the program does
what the narrative says.
