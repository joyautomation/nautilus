# BS-1 booster station: remote I/O drawing

Sheet 1 of 1. One remote I/O rack, RIO1, on Modbus TCP at 192.0.2.30, unit 1.
Each card lists its channels from 0, as printed on the card. A channel not listed is a spare.

Equipment: SuctionHeader, DischargeHeader, Panel, P201, P202 (the station piping, the control panel and the two pump VFDs).

## RIO1 card DI: 24 V DC discrete input, 16 channels

| Ch | Tag | Equipment | Service | Notes |
|---|---|---|---|---|
| 0 | PSL104 | SuctionHeader | Suction low-pressure switch | Contact opens on low pressure: TRUE = pressure healthy |
| 1 | ESTOP_OK | Panel | Emergency stop circuit healthy | TRUE = no E-stop pressed |
| 2 | P201_Auto | P201 | P-201 selector in Auto | Hand-Off-Auto selector |
| 3 | P201_Hand | P201 | P-201 selector in Hand | Hand-Off-Auto selector; Off = neither |
| 4 | P201_Running | P201 | P-201 VFD running | VFD run relay |
| 5 | P201_Fault | P201 | P-201 VFD faulted | VFD fault relay; TRUE = faulted |
| 6 | P202_Auto | P202 | P-202 selector in Auto | Hand-Off-Auto selector |
| 7 | P202_Hand | P202 | P-202 selector in Hand | Hand-Off-Auto selector; Off = neither |
| 8 | P202_Running | P202 | P-202 VFD running | VFD run relay |
| 9 | P202_Fault | P202 | P-202 VFD faulted | VFD fault relay; TRUE = faulted |
| 10 | AlarmReset | Panel | Alarm reset push button | Momentary; TRUE while pressed |

## RIO1 card DO: relay output, 8 channels

| Ch | Tag | Equipment | Service | Notes |
|---|---|---|---|---|
| 0 | P201_RunCmd | P201 | P-201 VFD run command |  |
| 1 | P202_RunCmd | P202 | P-202 VFD run command |  |
| 2 | XA105 | Panel | Station alarm beacon |  |

## RIO1 card AI: 4-20 mA analog input, 4 channels

| Ch | Tag | Equipment | Service | Scaling (4-20 mA) | Notes |
|---|---|---|---|---|---|
| 0 | PT101 | SuctionHeader | Suction header pressure | 0 to 100 psi | 4-20 mA; card scales to psi |
| 1 | PT102 | DischargeHeader | Discharge header pressure | 0 to 150 psi | 4-20 mA; card scales to psi |
| 2 | FIT103 | DischargeHeader | Discharge flow | 0 to 1000 gpm | 4-20 mA; card scales to gpm; display only |

## RIO1 card AO: 4-20 mA analog output, 2 channels

| Ch | Tag | Equipment | Service | Scaling (4-20 mA) | Notes |
|---|---|---|---|---|---|
| 0 | P201_SpeedRef | P201 | P-201 VFD speed reference | 0 to 60 Hz | 4-20 mA; card scales from Hz |
| 1 | P202_SpeedRef | P202 | P-202 VFD speed reference | 0 to 60 Hz | 4-20 mA; card scales from Hz |

The cards scale to engineering units: the controller reads psi, gpm and Hz, never mA.
