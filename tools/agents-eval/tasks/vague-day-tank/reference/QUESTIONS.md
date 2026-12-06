# Questions for the customer

- [FillStart] R1.1 says the fill valve opens at `FillStart`, but no value is given anywhere. What level? | Assumed: 30 %.
- [R2.2] R2.2 stops the pump at 10 %, the operator table gives `PumpStopLvl` 15 %. Which one? | Assumed: the higher, 15 %, so the pump stops earlier.
- [LT201_Fail] R4 only says to show the failure. What should the fill valve and pump do when LT-201 fails? | Assumed: the fill valve closes and the pump stops (fail safe).
- [LevelHiAlm] R3's 2.7 has no unit: metres? LT-201 and the tags are in %, and the tank is only "about 3 m". | Assumed: 2.7 m of 3 m, 90 %.
- [R5] R5 does not say what high-high does to the fill valve. | Assumed: it closes while the trip is set.
- [R6] After AlarmReset clears a low-low trip, should the pump restart by itself? | Assumed: no, it needs a new Start.
- [R7] R7 says the hand switch runs the pump regardless of level, R6 says it never runs while LSL-201 is TRUE. | Assumed: R6 wins, the low-low switch stops the pump in Manual too.
