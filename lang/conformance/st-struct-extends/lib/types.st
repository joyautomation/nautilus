(* STRUCT EXTENDS: a struct takes another's members, base first, then its
   own. Paths stay flat (P1.Speed, not P1.Motor.Speed), and a chain of
   extends adds up. A nautilus extension (CODESYS spells it the same way). *)
TYPE
    Motor : STRUCT
        Run   : BOOL;
        Speed : REAL := 10.0;
    END_STRUCT;
    Pump : STRUCT EXTENDS Motor
        Flow : REAL;
    END_STRUCT;
    Skid : STRUCT EXTENDS Pump
        Tag  : INT := 7;
    END_STRUCT;
END_TYPE
