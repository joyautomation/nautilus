### Added

- Array initial values in Structured Text declarations: `[1, 2, 3]`, repeat counts `n(v)`, nested and row-order lists, arrays of structures. The Logix writer writes a list on a program's one-dimensional array of numbers or BOOLs (ladder and ST); it and the Siemens writer refuse other lists on a variable.
- Logix import keeps the values of a program's array that stays its program's `VAR` (several programs, or `<Program>_<Tag>` is taken) as a `[...]` list, where they were noted as not carried.
