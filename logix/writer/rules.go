package writer

// The rule table: every reason the Logix target refuses a construct, with
// a stable identifier. The editor (`naut lsp`, internal/lsp/logix.go),
// `naut check --target logix` and `naut logix write` run the same
// lowering, so a rule fires in the editor on the keystroke that introduces
// the construct and never for the first time at import or build
// (logix-authoring.md §5.1).
//
// A rule's message names the construct and, where Logix has one, the
// alternative (TestRefusalsNameTheAlternative). When a failure first shows
// up at SDK import or build instead of here, the fix is a new row in this
// table, not a workaround (§7a, "errors surface late").
const (
	ruleFunctionBlock = "logix/function-block" // user FUNCTION_BLOCK defined in the file
	ruleVarSection    = "logix/var-section"    // VAR_INPUT & co. in a program
	ruleType          = "logix/type"           // a type with no v1 mapping
	ruleTime          = "logix/time"           // TIME outside a timer preset
	ruleArrayShape    = "logix/array-shape"    // lower bound, dimensions, BOOL×32
	ruleArrayInit     = "logix/array-init"     // array initializer
	ruleInit          = "logix/init"           // unreadable initial value
	rulePragma        = "logix/pragma"         // a (* @logix key: value *) pragma that cannot be used
	// ruleConstantWrite is declared in constwrite.go.
	// ruleSystemTag is declared in uses.go.
)

// The Logix target's warning rules a project or a POU can switch off
// (warningRules): `check: disable: [logix/local-module]` in nautilus.yaml,
// or `(* @allow logix/pair-state: reason *)` in a POU header.
const (
	// PairStateRule: a program reads a nautilus pair's state, a constant
	// on this target (PairStateWarning).
	PairStateRule = "logix/pair-state"
	// LocalModuleRule: the processor's own Local module is not known
	// (LocalModuleWarning), or its embedded module is missing from the
	// hardware configuration (EmbeddedModuleWarning).
	LocalModuleRule = "logix/local-module"
	// STSourceRule: a routine's own text could not be proved to say what
	// the tree says, so it goes from the tree, without its comments and
	// layout (stcheck.go).
	STSourceRule = "logix/st-source"
	// RestartRule: members nautilus starts over on a restart keep their
	// values on Logix (naut check).
	RestartRule = "logix/restart"
	// DownloadsNoAgentRule / DownloadsNoSerialRule: downloads: allowed with
	// no target.logix.agent (--agent or NAUTILUS_LOGIXD_URL then pick the
	// logixd) or no target.logix.serial (any controller of that name at
	// that path takes the download), as naut check reports them (#1795).
	DownloadsNoAgentRule = "logix/downloads-no-agent"
	// DefinitionsRefusedRule is naut check's word ahead of a write that
	// ruleDefinitions would refuse.
	DefinitionsRefusedRule = "logix/definitions-refused"
	// TagDataUnkeptRule is naut check's word on a tag whose data the
	// import kept as its upload had it (target.logix.definitions.tags)
	// and that a download would start at the project's value instead.
	TagDataUnkeptRule     = "logix/tag-data-unkept"
	DownloadsNoSerialRule = "logix/downloads-no-serial"
	// TagNotWrittenRule: a tag no program names that the Logix subset
	// cannot carry, left out of a write of every tag (Options.AllTags).
	TagNotWrittenRule = "logix/tag-not-written"
	// AliasSharedInputRule: two tags alias one rack input point, which
	// Logix allows and existing controllers have (AliasProblems).
	AliasSharedInputRule = "logix/alias-shared-input"
)

const (
	ruleName           = "logix/name"            // Logix tag naming limits
	ruleFB             = "logix/fb"              // a block the v1 subset lacks
	ruleFBPin          = "logix/fb-pin"          // a pin binding with no mapping
	ruleFBNoOutput     = "logix/fb-no-output"    // a rung that ends on a user block with no VAR_OUTPUT
	ruleMessage        = "logix/message"         // a READ/WRITE the MSG it is written as cannot say
	ruleGlobalInstance = "logix/global-instance" // a global READ/WRITE instance (#1661)
	rulePreset         = "logix/preset"          // PT / PV that is not a literal or a variable
	ruleReset          = "logix/reset"           // CTU R that is not a plain reference
	ruleTOFPosition    = "logix/block-position"  // TOF or CTU inside a branch
	ruleFn             = "logix/fn"              // a function contact that is not a compare
	ruleOperand        = "logix/operand"         // a compare operand that is an expression
	ruleCoilEdge       = "logix/coil-edge"       // ( P X ) / ( N X ) beside ( RETURN ) or a second write of its tag
	ruleCoilPosition   = "logix/coil-position"   // a mid-rung coil the writer cannot place
	ruleRungOrder      = "logix/rung-order"      // a rung read or written out of order by a copy or a preset the writer moves off it
	ruleONSStorage     = "logix/ons-storage"     // an @logix ONS marker that fits no edge, or a storage bit something else names
	ruleRail           = "logix/rail"            // a rung, or a leg at the right rail, that ends in an input instruction
	ruleVerbatimRung   = "logix/verbatim-rung"   // a rung kept as Logix text (@logix verbatim); ld.VerbatimRule
	ruleResetAfter     = "logix/reset-after"     // an @logix reset: after on a timer whose Reset is not its own done bit, or one a rung outside the timer's rung and its reset reads
	ruleResetUnused    = "logix/reset-unused"    // an @logix reset: RES on a counter no rung resets
	ruleMember         = "logix/member"          // an accessor into a type with no Logix shape
	ruleST             = "logix/st"              // an ST statement or function with no Logix form
	ruleDataOp         = "logix/data-op"         // an assignment with no Logix data instruction or expression
	ruleConversion     = "logix/conversion"      // an X_TO_Y Logix would compute differently, or not at all
	ruleIOModule       = "logix/io-module"       // an alias of a rack point whose module the hardware lacks
	ruleAliasShared    = "logix/alias-shared"    // two tags aliasing one rack output point
	ruleHardware       = "logix/hardware"        // a hardware configuration for another controller
	ruleDefinitions    = "logix/definitions"     // a carried definition that cannot go back as the controller had it
)

// Rules lists every rule with a one-line description, for documentation
// and for the check command's --list-rules.
var Rules = []struct{ ID, Description string }{
	{ruleFBD, "an FBD construct a Logix FBD routine has a form for (no output binding or ENO, an instance called once, a block Logix FBD has), and a drawing the writer can give back (@logix-merged, @own-boxes)"},
	{ruleFunctionBlock, "user FUNCTIONs have no Logix form (inline them); a FUNCTION_BLOCK becomes an Add-On Instruction, which cannot reach a controller tag"},
	{ruleVarSection, "a program's VAR and VAR_EXTERNAL map to Logix tags; a program takes no parameters"},
	{ruleType, "the types are BOOL, SINT, INT, DINT, REAL, LREAL, STRING (and an alias of it with its @logix STRING n length), TON, TOF, CTU, library STRUCTs (UDTs), enumerations (DINT, members as their values) and user blocks (AOIs); an AOI takes structures, strings and arrays only as VAR_IN_OUT"},
	{ruleTime, "a TIME variable is carried as DINT milliseconds only where it feeds a preset (a STRUCT's TIME member is a DINT wherever it is used)"},
	{ruleArrayShape, "arrays start at 0, are one-dimensional, and BOOL arrays are a multiple of 32"},
	{ruleArrayInit, "a [...] initial value is written only for a program's own one-dimensional array of numbers or BOOLs"},
	{ruleInit, "an initial value must be a literal the tag can carry"},
	{rulePragma, "a (* @logix key: value *) pragma gives a member, parameter or block the Logix attributes the language does not model (external-access, radix, constant, required, visible, hidden, revision, vendor, class); it binds to the declaration on its line or the line below, and a bad key, value or binding is an error"},
	{ruleSystemTag, "a program reads a nautilus runtime system tag (__SubstitutesUnacked, __Substitute_Expired, __Substitute_Fault, <input>__Substituted); a controller has none of them yet (#1808)"},
	{PairStateRule, "a warning: TAKEOVER_SCAN, HOT_TAKEOVER, PEER_READY, TAKEOVERS and TAKEOVER_HOLD read a nautilus pair, and are constants (FALSE, 0) on this target, so logic gated on them never runs there"},
	{LocalModuleRule, "a warning: the writer does not know the processor's own Local module, so it writes the 1756-L85E's with only the catalog number changed; give target.logix.hardware the processor's. Also when a CompactLogix 5370 L1's target.logix.hardware lacks its embedded Discrete_IO module, which Logix Designer would add at its defaults"},
	{STSourceRule, "a warning: the text of an ST routine, read once more as Logix reads it, did not hold the tokens the tree renders to (a comment that would switch code off, a character Logix has no token for, a REGION), so the routine is written from the tree, without its comments and layout"},
	{RestartRule, "a warning: a memory member nautilus starts from its initial value on every restart keeps its value across a power cycle on Logix, as every Logix tag does"},
	{DownloadsNoAgentRule, "a warning: target.logix.downloads is allowed but target.logix.agent is not set, so a download confirmed by flags goes to whichever logixd --agent or NAUTILUS_LOGIXD_URL names"},
	{DownloadsNoSerialRule, "a warning: target.logix.downloads is allowed but target.logix.serial is not set, so any controller with the right name at the path takes the download"},
	{ruleName, "names, as the controller has them (retain_ is its retain, Line_Speed program Line's Speed): at most 40 characters, no consecutive or trailing underscores, no operator or literal of Logix (AND, MOD, TRUE) for a tag (a type's member may be called any word but TRUE and FALSE), none of the 25 words Logix refuses (IF, RETURN, …) for a tag, type, block, parameter or local, no type of its own (INT, TIMER) for a type or block, and no two tags of one name; a generated storage bit is never shared by two instructions"},
	{TagNotWrittenRule, "a warning: with target.logix.all-tags, a tag of the tag file that no program names and the Logix subset cannot carry (a LINT, a name Logix does not take) is not written, so a download leaves it out of the controller"},
	{ruleFB, "TP, CTD, CTUD and R_TRIG/F_TRIG instances are not in the v1 subset, but for an R_TRIG whose storage bit the rung's header names (logix/ons-storage); user blocks are, as AOIs"},
	{ruleMessage, "a READ or WRITE is an MSG on a ladder rung: ID a channel of type cip, VAR_1 a constant tag path, RD_1 / SD_1 a tag, one call per instance"},
	{ruleGlobalInstance, "a global READ/WRITE instance: a message is a tag of the program that sends it"},
	{ruleFBPin, "timers bind PT (TONR also Reset), counters PV and R, user blocks their declared parameters, an ST call's expression inputs stored into the instance's parameter ahead of the call, whose values then may not read that parameter; the rung's power drives IN, or a user block's first unbound BOOL input"},
	{ruleResetAfter, "a timer's @logix reset: after (an import's RES right after the TON) needs Reset := its own done bit and no rung but the TON's own, after the call, to read the timer (nothing writes it after the call, and the TON is called once): the controller shows the done bit between the TON and the RES only"},
	{ruleResetUnused, "a warning: a counter's @logix reset: RES (an import's RES, written back as RES) where no rung binds the counter's R, so the pragma has nothing to write"},
	{ruleVerbatimRung, "a warning: a rung kept as Logix text (@logix verbatim, from an import that could not carry it) is written back unchanged, and nautilus does not run or simulate it"},
	{ruleVerbatimOperands, "a rung kept as Logix text names exactly its operands: the tags its text names are the pragma's operands: '...' (nautilus names, folded), each a declared variable, and no rack point; otherwise the text would no longer say what the program means"},
	{ruleFBNoOutput, "a rung must not end on a call of a user block that declares no VAR_OUTPUT (the Logix build wants an output instruction at the right rail): give the block a VAR_OUTPUT, which may stay unwired, or put a coil after the call"},
	{rulePreset, "a preset is a literal or a declared variable"},
	{ruleReset, "a counter reset is a plain BOOL reference"},
	{ruleTOFPosition, "a TOF or CTU sits on the rung itself, not inside a branch: its done bit outlives its rung-in"},
	{ruleFn, "function contacts are the compares GT GE LT LE EQ NE, and FIRST_SCAN() (S:FS)"},
	{ruleOperand, "a compare operand must be a reference, a literal, or an expression Logix can spell (CMP)"},
	{ruleCoilEdge, "an edge coil ( P X ) / ( N X ) at the rung's right end may share it with other coils (plain, set, reset, edge) behind a condition (written as OSR/OSF in a leg of the output branch); not with ( RETURN ), not with a second coil there on its own tag (however spelled), and a rung with no condition ahead of it is refused"},
	{ruleONSStorage, "a rung header's @logix ONS x=st (an import's one-shot) names the storage bit of an edge the writer writes as an ONS: +x or -x at the head of the rung or of a branch leg the rail feeds, or a lone ( P x ) at the rung's end; or, with x an instance, of the rung's whole condition: a x:R_TRIG() on the rung itself with no pin bound, behind a condition and ahead of an output, the rung's only one-shot, no user block called behind it, x named nowhere else; st is a BOOL (or a bit) that nothing else in the program or block names, nor (a project tag) any other program file or an alias, not even a contact or an index, and no other one-shot uses; in a block it is a VAR of the block, never a parameter; and every edge on a tag a marker names is of one kind (+x, -x or ( P x )), marker or not, as their order alone matches the markers to them"},
	{ruleRungOrder, "two orders, no more: nothing later on a rung than a call names the target of its output copy (`Out => t`, copied on a rung after the rung) or stores into the output it copies; and nothing earlier on a rung writes, or copies, what a preset, a reset or an edge's one-shot the writer sets ahead of the rung reads. Not covered: a read, ahead of a block on its rung, of what such a rung sets (`GT(k.PV, 2) k:CTU(PV := D)`). The way out: read the block's own member there, or move the read or the write to a rung of its own"},
	{ruleCoilPosition, "a coil mid-rung or in a branch leg is written in place (OTE, OTL, OTU, OSR, OSF), but not ahead of an Add-On Instruction call, nor on a tag a helper rung the writer adds (an edge contact's one-shot, a reset, an output copy) names"},
	{ruleRail, "a rung, and every leg of a branch at its right end, ends in an output instruction (a coil, a block, an assignment): Logix does not build a rung with a contact or a compare at the right rail"},
	{ruleProgramTag, "a routine of one Logix program names only that program's tags and the controller's (a tag's logix: { program: P }); a program's tag is not declared twice"},
	{ruleMember, "member access is only into timer, counter and user-block instances and declared STRUCT types"},
	{ruleST, "ST: RETURN, CONTINUE, MIN/MAX/LIMIT/SEL/MUX, ATAN2 and user calls have no Logix form; strings only as CONCAT, DINT_TO_STRING, STRING_TO_DINT/INT/REAL as the whole right-hand side, LEN and compares (#1842)"},
	{StringUnmeasuredRule, "a warning: a string instruction's behaviour at an edge (text that is not a number, a result longer than the destination) is not measured on a controller (#1842)"},
	{ruleDataOp, "an assignment is MOVE/ADD/SUB/MUL/DIV/ABS or a CPT expression; no comparisons, booleans, or functions Logix cannot spell"},
	{ruleIOModule, "an alias of a rack point (Local:1:I.Data.3, Remote1:1:I.Data.0, Drive1:I.Speed) needs that module in the hardware configuration (target.logix.hardware)"},
	{ruleAliasShared, "two tags alias one rack output point: two tags would drive one output"},
	{AliasSharedInputRule, "two tags alias one rack input point: Logix allows it, and the program reads one signal under two names (a warning)"},
	{ruleConstantWrite, "logic writes a tag marked @logix constant: true (an assignment, a coil, an output binding); Studio refuses that on verify"},
	{ruleHardware, "the hardware configuration's Local module is the target's processor, at the target's revision"},
	{ruleDefinitions, "the definitions no program uses go back as the controller had them (target.logix.definitions): the file is the one the import wrote, and none of them was edited or needs a definition that changed"},
	{TagDataUnkeptRule, "a warning: a tag whose value the import kept as its upload had it (target.logix.definitions.tags) changed in the project, or in its type's source, since the import, so a download that writes its value starts it at the project's"},
	{DefinitionsRefusedRule, "a warning: a write of the whole project would be refused, because a definition no program uses cannot go back as the controller had it (logix/definitions says which and why when it is written); an online edit and write --onto are not held up"},
	{ruleConversion, "ST conversions are written so Logix computes nautilus's result: REAL → integer only as the whole right-hand side of an assignment to a tag of that integer type (the store rounds), TRUNC_<int> only as the whole right-hand side of an integer assignment, no integer / whose quotient meets a REAL, in ST or on a rung (DIV, CPT, CMP), since Logix divides it in REAL, no unsigned, bit-string, LINT or LTIME conversions, STRING ones only as DTOS/STOD/STOR, BOOL → number and int → LREAL only as a whole right-hand side, int → REAL of a tag or literal"},
}
