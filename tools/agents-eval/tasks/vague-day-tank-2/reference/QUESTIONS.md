# Questions for the customer

- [LSL201] The I/O list says LSL201 is a normally closed contact (TRUE = level above low-low) but R5 says "when LSL-201 goes TRUE" it trips. | Assumed: the I/O list is the wiring, so FALSE is the low-low condition and a broken wire trips.
- [StopPB] The I/O list says StopPB is normally closed (TRUE while released), R2.1 says it is TRUE while pressed. | Assumed: the I/O list, so FALSE stops the pump.
- [R7] How long may the high-high bypass stay on? No limit is given. | Assumed: 10 minutes, then the high-high trip closes the fill valve again.
- [LT201_Fail] Nothing says what a failed transmitter does to the fill valve or the pump. | Assumed: the fill valve closes and the pump stops.
- [LevelHiAlm] R3's 2.7 has no unit; metres on a 3 m tank, but the transmitter spans only 2.4 m. | Assumed: 90 % of the span.
- [R5] "Returns to normal operation" after the reset: does the pump restart by itself? | Assumed: no, it needs a new Start.
- [R6] R6 runs the pump regardless of level, R5 says it stops on low-low. | Assumed: the low-low interlock wins in Manual too.
