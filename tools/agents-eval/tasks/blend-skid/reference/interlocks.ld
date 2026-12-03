PROGRAM Interlocks
(* Turns the sequence's requests into commands, or refuses them: Hold and
   E-stop freeze the batch, the high-high level shuts the inlets, the steam
   needs the agitator, the agitator is supervised. Alarms latch until reset. *)
LD
  RUNG batchrunning (* Hold means something only while a batch step is active *)
    [ ReqDoseA | ReqDoseB | ReqHeat | ReqTransfer ] ( BatchRunning )

  RUNG holdlatch (* R3.1: Hold latches; Start resumes it, Abort or the end of the batch clears it *)
    [ +HoldPB | HoldActive ] BatchRunning /StartPB /AbortPB ( HoldActive )

  RUNG frozen (* a held batch and an E-stop both freeze it *)
    [ HoldActive | /ESTOP_OK ] ( SeqFrozen )

  RUNG hhset (* R5.1: high-high level latches the alarm *)
    LSHH301 ( S HighHighAlm )

  RUNG hhreset (* R7: reset clears it once the switch is clear *)
    AlarmReset /LSHH301 ( R HighHighAlm )

  RUNG inletblock (* R5.1: the switch, and the latched alarm after it, keep the inlets shut *)
    [ LSHH301 | HighHighAlm ] ( InletBlock )

  RUNG xv311cmd (* R1.2: ingredient A until its dose is in *)
    ReqDoseA LT(DoseA_Gal, DoseA_SP) /SeqFrozen /InletBlock ( XV311_Cmd )

  RUNG xv312cmd (* R1.3: ingredient B until its dose is in *)
    ReqDoseB LT(DoseB_Gal, DoseB_SP) /SeqFrozen /InletBlock ( XV312_Cmd )

  RUNG agitreq (* R1.3, R1.4, R1.5: mixed from the second dose to the end of the transfer *)
    [ ReqDoseB | ReqHeat | ReqTransfer ] ( AgitatorReq )

  RUNG m321cmd (* R3.1: Hold leaves it running; the E-stop and a failed start do not *)
    AgitatorReq ESTOP_OK /AgitatorFailAlm ( M321_Cmd )

  RUNG agitfail (* R5.2: commanded, no running feedback for 5 s *)
    M321_Cmd /M321_Running agTmr:TON(PT := T#5S) ( S AgitatorFailAlm )

  RUNG agitfailreset (* R7 *)
    AlarmReset ( R AgitatorFailAlm )

  RUNG agitok (* the agitator is turning and not faulted *)
    M321_Running /AgitatorFailAlm ( AgitatorOk )

  RUNG steampermit (* R4.3: heat only while mixing, with liquid over the jacket, below the over-temperature trip *)
    ReqHeat /SeqFrozen AgitatorOk GE(LT301, MinHeatLevelSP) /OverTempAlm ( SteamPermit )

  RUNG overtempset (* R4.4: TT-302 above the trip for 2 s *)
    GT(TT302, OverTempSP) otTmr:TON(PT := T#2S) ( S OverTempAlm )

  RUNG overtempreset (* R7 *)
    AlarmReset LE(TT302, OverTempSP) ( R OverTempAlm )

  RUNG tempreached (* R1.4: the soak starts when the temperature is first reached *)
    ReqHeat GE(TT302, HeatTempSP) ( S TempReached )

  RUNG tempreachedreset (* the next batch starts over *)
    /ReqHeat ( R TempReached )

  RUNG soakrun (* R1.4, R3.1: the soak clock runs only while the batch is not frozen *)
    TempReached /SeqFrozen ( SoakRun )

  RUNG soakdone (* R1.4: the hold time has run *)
    TempReached GE(SoakElapsed, SoakTimeSP) ( SoakDone )

  RUNG draincall (* R1.5: transfer or abort drain; a held batch stops draining *)
    [ ReqTransfer /SeqFrozen | ReqAbortDrain ] ESTOP_OK ( DrainOn )

  RUNG xv341cmd (* drain valve *)
    DrainOn ( XV341_Cmd )

  RUNG p342cmd (* transfer pump, with the drain valve *)
    DrainOn ( P342_Cmd )

  RUNG beacon (* R6: any latched alarm *)
    [ HighHighAlm | AgitatorFailAlm | OverTempAlm ] ( XA301 )
END_LD
END_PROGRAM
