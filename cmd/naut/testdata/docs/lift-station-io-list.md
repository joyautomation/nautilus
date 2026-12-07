# I/O list: lift-station

## Modules

| Module | Driver | Connection | Channels | Description |
| --- | --- | --- | --- | --- |
| RIO | modbus | endpoint 192.168.20.20, unit-id 3 | 8 DI, 2 AI | Wet-well remote I/O |
| P101 | modbus | endpoint 192.168.20.11, unit-id 1 |  | P-101 VFD |
| P102 | modbus | endpoint 192.168.20.12, unit-id 2 |  | P-102 VFD |

## Signals

| Signal | Tag | Area | Address | Kind | Type | Range | Unit | Fail state | Instrument | Description |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| WetWell.Level | LIT101_Level | Station | RIO.AI0 | AI |  | 0 to 100 | % |  | LIT-101 | Wet-well level (LIT-101) |
| WetWell.Flow | FIT101_Flow | Station | RIO.AI1 | AI |  | 0 to 1000 | gpm |  | FIT-101 | Discharge flow (FIT-101) |
| WetWell.HiHi | LSHH101 | Station | RIO.DI0 | DI |  |  |  |  | LSHH-101 | High-high float (LSHH-101) |
| WetWell.LoLo | LSLL101 | Station | RIO.DI1 | DI |  |  |  |  | LSLL-101 | Low-low float (LSLL-101) |
| P101.SealFail | P101_SealFail | Station | RIO.DI2 | DI |  |  |  |  |  | P-101 seal-leak probe |
| P101.OverTemp | P101_OverTemp | Station | RIO.DI3 | DI |  |  |  |  |  | P-101 motor over-temperature |
| P102.SealFail | P102_SealFail | Station | RIO.DI4 | DI |  |  |  |  |  | P-102 seal-leak probe |
| P102.OverTemp | P102_OverTemp | Station | RIO.DI5 | DI |  |  |  |  |  | P-102 motor over-temperature |
| (spare) |  |  | RIO.DI6 | DI |  |  |  |  |  |  |
| (spare) |  |  | RIO.DI7 | DI |  |  |  |  |  |  |
| P101.Running | P101_Running | Station | P101 | DI |  |  |  |  |  | P-101 VFD running feedback |
| P101.VfdFault | P101_VfdFault | Station | P101 | DI |  |  |  |  |  | P-101 VFD fault |
| P101.SpeedHz | P101_SpeedHz | Station | P101 | AI |  |  | Hz |  |  | P-101 VFD speed feedback |
| P101.Amps | P101_Amps | Station | P101 | AI |  |  | A |  |  | P-101 motor current |
| P101.RunCmd | P101_RunCmd | Station | P101 | DO |  |  |  |  |  | P-101 run command |
| P101.SpeedCmd | P101_SpeedCmd | Station | P101 | AO |  |  | Hz |  |  | P-101 speed command |
| P102.Running | P102_Running | Station | P102 | DI |  |  |  |  |  | P-102 VFD running feedback |
| P102.VfdFault | P102_VfdFault | Station | P102 | DI |  |  |  |  |  | P-102 VFD fault |
| P102.SpeedHz | P102_SpeedHz | Station | P102 | AI |  |  | Hz |  |  | P-102 VFD speed feedback |
| P102.Amps | P102_Amps | Station | P102 | AI |  |  | A |  |  | P-102 motor current |
| P102.RunCmd | P102_RunCmd | Station | P102 | DO |  |  |  |  |  | P-102 run command |
| P102.SpeedCmd | P102_SpeedCmd | Station | P102 | AO |  |  | Hz |  |  | P-102 speed command |

22 signals, 2 of them spare.
