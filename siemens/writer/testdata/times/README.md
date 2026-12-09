# times fixture (#1304)

TIME and LTIME as the Siemens writer writes them (times.go). nautilus holds both as a 64-bit count of milliseconds. TIA's TIME is a 32-bit count of milliseconds; its LTIME is a 64-bit count of nanoseconds.

- **Arithmetic** (`+ - * / MOD`, unary `-`): LINT arithmetic on the milliseconds.
  - A TIME reads as `TIME_TO_LINT`.
  - An LTIME reads as `LTIME_TO_LINT(…) / 1000000`.
  - A literal reads as `LINT#<ms>`.
  - `/` and `MOD` use the guarded functions (`x / 0` is 0).
- **Stores** into a TIME saturate with `LIMIT` at ±2^31 ms, and the store is warned. Stores into an LTIME saturate at ±9223372036854 ms, then `* 1000000`.
- **Comparisons**:
  - TIME with TIME, or LTIME with LTIME, are native.
  - Anything with arithmetic, an LTIME beside another type, or a literal beyond the CPU's TIME compares the milliseconds.
- **Conversions** to and from LTIME go through the milliseconds. REAL ↔ LTIME goes through LINT.
- **Timers and FBs**: a timer's PT, an FB's LTIME pins and `MAX` of TIME with LTIME all take the same store.
- **Start values**: an LTIME starts at an `LT#` literal: `l1 := LT#30d`, and the tag `Long` from its manifest init `T#100d`.

**Offline only:** not compiled on TIA and not run on the bench CPU. The spellings to compile and the values to compare against `naut run` are listed on #1802.
