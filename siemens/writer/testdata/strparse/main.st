PROGRAM main
(* STRING to BOOL and to the bit strings (#1375), and the conversions of
   them back to STRING that need no helper. *)
VAR_EXTERNAL
    Msg : STRING;
    Go : BOOL;
    N : DINT;
END_VAR
VAR
    b : BOOL;
    bv : BYTE;
    w : WORD;
    dw : DWORD;
    lw : LWORD;
    t : TIME;
    s : STRING;
END_VAR
    b := STRING_TO_BOOL(Msg);
    bv := STRING_TO_BYTE(Msg);
    w := STRING_TO_WORD(Msg);
    dw := STRING_TO_DWORD(Msg);
    lw := STRING_TO_LWORD(Msg);
    Go := NOT STRING_TO_BOOL('true') OR b;
    w := STRING_TO_WORD('16#FF') + w;
    t := T#5s;
    s := TIME_TO_STRING(t);
    s := BYTE_TO_STRING(bv);
    s := LWORD_TO_STRING(lw);
    N := DWORD_TO_DINT(dw);
END_PROGRAM
