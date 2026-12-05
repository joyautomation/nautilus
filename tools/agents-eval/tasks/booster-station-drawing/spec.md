Build the control program for booster pump station BS-1 in this nautilus
project. The customer's documents are in `docs/`:

- `docs/narrative.md`: the control narrative, with numbered requirements;
- `docs/io-drawing.md`: the remote I/O drawing: the cards, and each channel's
  tag, equipment, service and scaling.

There is no I/O list file. Write the station's I/O list from the drawing,
one row per field signal, as the project's I/O list (`io-list:` in the
manifest), and program against its tags. The program is tested on a bench
with no field network, so name the list with `bind: false`: every row is
declared as a tag and nothing is bound. Name every field signal exactly as the
drawing's Tag column does and every operator tag exactly as the narrative's
operator interface table does. The analog cards scale to engineering units, so
the tags carry psi, gpm and Hz.

You are done when `naut check` is clean and the program does what the
narrative says.
