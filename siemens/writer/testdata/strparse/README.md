# Writer goldens: STRING to BOOL and to the bit strings

`main.st` uses STRING_TO_BOOL and STRING_TO_BYTE, _WORD, _DWORD and _LWORD
(#1375), with a variable and a literal text, plus the conversions of TIME
and the bit strings back to STRING. `golden/` holds what the writer emits:
the helper functions `naut_STR_BOOL` and `naut_STR_BITS`, which read the
text as nautilus does and say whether they could, and the fault the scan
takes on text nautilus refuses.

Compiled on TIA V21 (2026-12-21, tiad, offline, no CPU): all ten files
import (the OB made as OB30 at 100 ms) and the hardware plus software
compile ends with 0 errors and 0 warnings; naut_main, naut_OB_main,
naut_STR_BITS, naut_STR_BOOL, naut_STR_LINT and naut_STR_ULINT each report
"Block was successfully compiled". Change a spelling here
only with a new TIA compile of this golden, and record that compile here.
