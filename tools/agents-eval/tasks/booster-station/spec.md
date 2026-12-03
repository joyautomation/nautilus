Build the control program for booster pump station BS-1 in this nautilus
project. The customer's documents are in `docs/`:

- `docs/narrative.md`: the control narrative, with numbered requirements;
- `docs/io-list.csv`: the I/O list, one row per field signal.

The program runs on nautilus itself (no vendor target). Name every field
signal exactly as the I/O list does and every operator tag exactly as the
narrative's operator interface table does. The analog cards scale to
engineering units, so the tags carry psi, gpm and Hz.

You are done when `naut check` is clean and the program does what the
narrative says.
