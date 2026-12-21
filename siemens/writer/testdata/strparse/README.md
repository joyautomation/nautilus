# Writer goldens: STRING to BOOL and to the bit strings

`main.st` uses STRING_TO_BOOL and STRING_TO_BYTE, _WORD, _DWORD and _LWORD
(#1375), with a variable and a literal text, plus the conversions of TIME
and the bit strings back to STRING. `golden/` holds what the writer emits:
the helper functions `naut_STR_BOOL` and `naut_STR_BITS`, which read the
text as nautilus does and say whether they could, and the fault the scan
takes on text nautilus refuses.

Not yet compiled on TIA: the TIA bench VM lost its STEP 7 Professional
licence (software import: "Necessary license 'STEP 7 Professional' is
missing", 2026-12-21), so the OB cannot be created. Change a spelling here
only with a new TIA compile of this golden, and record that compile here.
