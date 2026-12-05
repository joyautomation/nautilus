PROGRAM Duty
(* BS-1 protections, availability and lead/lag duty for P-201 and P-202. *)
VAR
    p201 : PumpCtl;
    p202 : PumpCtl;
END_VAR
LD
  RUNG suctlowtimed (* R4.1: PT-101 low for 5 s *)
    LT(PT101, LowSuctionSP) lsTmr:TON(PT := T#5S) ( SuctionLowTimed )

  RUNG suctlow (* R4.1: the switch trips at once, the transmitter after its delay *)
    [ SuctionLowTimed | /PSL104 ] ( LowSuctionCond )

  RUNG suctalmset (* R4.1 *)
    LowSuctionCond ( S LowSuctionAlm )

  RUNG suctalmreset (* R9: reset clears it only once the condition has gone *)
    AlarmReset /LowSuctionCond ( R LowSuctionAlm )

  RUNG suctblockset (* R4.1: auto duty stops on low suction *)
    LowSuctionCond ( S SuctionBlock )

  RUNG suctblockreset (* R4.2: 30 s of healthy suction lets auto duty restart by itself *)
    GT(PT101, LowSuctionResetSP) PSL104 rcTmr:TON(PT := T#30S) ( R SuctionBlock )

  RUNG highdisch (* R5.1: PT-102 high for 2 s *)
    GT(PT102, HighDischargeSP) hdTmr:TON(PT := T#2S) ( S HighDischargeAlm )

  RUNG highdischreset (* R5.2: reset only below the trip *)
    AlarmReset LT(PT102, HighDischargeSP) ( R HighDischargeAlm )

  RUNG stationok (* R2.1: automatic duty needs the operator, the stop circuit and no trip *)
    StationEnable ESTOP_OK /SuctionBlock /HighDischargeAlm ( StationOK )

  RUNG p201avail (* R3.3 *)
    P201_Auto /P201_Fault /P201_FailToRun ( P201_Avail )

  RUNG p202avail (* R3.3 *)
    P202_Auto /P202_Fault /P202_FailToRun ( P202_Avail )

  RUNG p201call (* lead, standing in for an unavailable lead, or called as lag *)
    StationOK P201_Avail [ EQ(LeadPump, 1) | /P202_Avail | LagCall ] ( P201_AutoCall )

  RUNG p202call (* lead, standing in for an unavailable lead, or called as lag *)
    StationOK P202_Avail [ EQ(LeadPump, 2) | /P201_Avail | LagCall ] ( P202_AutoCall )

  RUNG p201start (* P-201's starter *)
    p201:PumpCtl(Auto := P201_Auto, Hand := P201_Hand, AutoCall := P201_AutoCall,
                 Running := P201_Running, Fault := P201_Fault, EstopOk := ESTOP_OK,
                 Reset := AlarmReset, RunCmd => P201_RunCmd, AutoRun => P201_AutoRun,
                 HandRun => P201_HandRun, FailToRun => P201_FailToRun)

  RUNG p202start (* P-202's starter: the same block, a second instance *)
    p202:PumpCtl(Auto := P202_Auto, Hand := P202_Hand, AutoCall := P202_AutoCall,
                 Running := P202_Running, Fault := P202_Fault, EstopOk := ESTOP_OK,
                 Reset := AlarmReset, RunCmd => P202_RunCmd, AutoRun => P202_AutoRun,
                 HandRun => P202_HandRun, FailToRun => P202_FailToRun)

  RUNG anyautorun (* the station is running in Auto *)
    [ P201_AutoRun | P202_AutoRun ] ( AnyAutoRun )

  RUNG lagstart (* R2.4: 30 s well below setpoint calls the lag pump *)
    AnyAutoRun LT(PT102, LagStartP) lagOnTmr:TON(PT := T#30S) ( S LagCall )

  RUNG lagstop (* R2.4: 60 s above setpoint lets it go *)
    GT(PT102, LagStopP) lagOffTmr:TON(PT := T#60S) ( R LagCall )

  RUNG lagdrop (* a stopped station starts again on one pump *)
    /AnyAutoRun ( R LagCall )

  RUNG alternate (* R3.2: every station stop hands the lead to the other pump *)
    -AnyAutoRun { LeadPump := 3 - LeadPump }

  RUNG beacon (* R8: any latched alarm or drive fault *)
    [ LowSuctionAlm | HighDischargeAlm | P201_FailToRun | P202_FailToRun | P201_Fault | P202_Fault ] ( XA105 )
END_LD
END_PROGRAM
