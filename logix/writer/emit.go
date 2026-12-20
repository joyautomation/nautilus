package writer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// The L5X itself. Written by hand rather than through encoding/xml so the
// output has the exporter's own shape line for line: one element per
// line, CDATA on its own lines, attributes in Logix's order. That is what
// makes a generated project diff cleanly against an export of the same
// project — and it is what lang/l5x.Normalize was measured against.

func emit(lw *lowered, o Options) []byte {
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetName="%s" TargetType="Controller" ContainsContext="false" Owner="nautilus" ExportDate="%s" ExportOptions="References NoRawData L5KData DecoratedData Context Dependencies ForceProtectedEncoding AllProjDocTrans">`,
		attr(o.SoftwareRevision), attr(o.Controller), attr(o.ExportDate))
	// The processor's own Local module and family where Logix Designer's
	// export showed them, else the 1756-L85E's (LocalModuleWarning, #373).
	lm, _ := localModuleFor(o.ProcessorType, o.MajorRev)
	fam := lm.Family
	// The family's <Controller> attributes, in the export's order, with
	// target.logix.controller-attributes over the family's defaults.
	ca := controllerAttrs(fam, o.ControllerAttrs)
	timeSlice, tail, redundancy := "", "", ""
	if fam.TimeSlice {
		timeSlice = ` TimeSlice="20" ShareUnusedTimeSlice="1"`
		redundancy = ` IOMemoryPadPercentage="90" DataTablePadPercentage="50"`
	}
	if fam.EtherNetIPMode != "" {
		tail = fmt.Sprintf(` EtherNetIPMode="%s"`, attr(fam.EtherNetIPMode))
	}
	for _, k := range []string{"AutoDiagsEnabled", "WebServerEnabled", "DataExchangeId"} {
		if v, ok := ca[k]; ok {
			tail += fmt.Sprintf(` %s="%s"`, k, attr(v))
		}
	}
	w(`<Controller Use="Target" Name="%s" ProcessorType="%s" MajorRev="%s" MinorRev="%s"%s ProjectCreationDate="(pinned)" LastModifiedDate="(pinned)" SFCExecutionControl="CurrentActive" SFCRestartPosition="MostRecent" SFCLastScan="DontScan" ProjectSN="16#0000_0000" MatchProjectToController="false" CanUseRPIFromProducer="false" InhibitAutomaticFirmwareUpdate="%s" PassThroughConfiguration="EnabledWithAppend" DownloadProjectDocumentationAndExtendedProperties="true" DownloadProjectCustomProperties="true" ReportMinorOverflow="false"%s>`,
		attr(o.Controller), attr(o.ProcessorType), attr(o.MajorRev), attr(o.MinorRev), timeSlice, attr(ca["InhibitAutomaticFirmwareUpdate"]), tail)
	w(`<RedundancyInfo Enabled="false" KeepTestEditsOnSwitchOver="false"%s/>`, redundancy)
	w(`<Security Code="0" ChangesToDetect="16#ffff_ffff_ffff_ffff"/>`)
	w(`<SafetyInfo/>`)
	// The definitions no program uses, as the controller had them, after
	// the ones written here.
	carried := o.Definitions.section(false)
	if types := lw.writtenTypes(); len(types) > 0 || len(lw.usedStr) > 0 || carried != "" {
		w(`<DataTypes>`)
		lw.emitStringTypes(w)
		for _, u := range types {
			w(`<DataType Name="%s" Family="NoFamily" Class="User">`, attr(u.Name))
			if u.Desc != "" {
				w(`<Description>`)
				w(`%s`, cdata(u.Desc))
				w(`</Description>`)
			}
			w(`<Members>`)
			host := ""
			for _, m := range u.Members {
				radix := radixOf(m.DataType)
				if m.Struct != nil || m.Str {
					radix = "NullType"
				}
				// A member with a description is the element form Logix
				// exports: the <Description> inside, then </Member>.
				end := "/>"
				if m.Desc != "" {
					end = ">"
				}
				if m.radixOv != "" {
					radix = attr(m.radixOv)
				}
				ext := "Read/Write"
				if m.ext != "" {
					ext = attr(m.ext)
				}
				dataType, overlay := m.DataType, ""
				if m.host != "" { // a bit of the hidden SINT ahead of its first (hostBits)
					if m.host != host {
						w(`<Member Name="%s" DataType="SINT" Dimension="0" Radix="Decimal" Hidden="true" ExternalAccess="Read/Write"/>`, attr(m.host))
					}
					dataType, overlay = "BIT", fmt.Sprintf(` Target="%s" BitNumber="%d"`, attr(m.host), m.bit)
				}
				host = m.host
				w(`<Member Name="%s" DataType="%s" Dimension="%d" Radix="%s" Hidden="%t"%s ExternalAccess="%s"%s`, attr(m.Name), dataType, m.Dim, radix, m.hidden, overlay, ext, end)
				if m.Desc != "" {
					w(`<Description>`)
					w(`%s`, cdata(m.Desc))
					w(`</Description>`)
					w(`</Member>`)
				}
			}
			w(`</Members>`)
			w(`</DataType>`)
		}
		b.WriteString(carried)
		w(`</DataTypes>`)
	} else {
		w(`<DataTypes/>`)
	}
	if h := o.Hardware; h != nil {
		// The project's own I/O configuration, as its L5X has it.
		w(`%s`, h.modulesXML())
	} else {
		b.WriteString(generatedModules(o, lm, true))
	}
	emitAOIs(&b, lw, o)
	emitTags(&b, lw.ctrlTags, lw.keeper())
	w(`<Programs>`)
	w(`<Program Name="%s" TestEdits="false" MainRoutineName="%s" Disabled="false" UseAsFolder="false">`, attr(o.Program), attr(o.Routine))
	emitTags(&b, lw.progTags, lw.keeper())
	w(`<Routines>`)
	if lw.st {
		w(`<Routine Name="%s" Type="ST">`, attr(o.Routine))
		w(`<STContent>`)
		for i, line := range lw.stLines {
			w(`<Line Number="%d">`, i)
			w(`%s`, cdata(line))
			w(`</Line>`)
		}
		w(`</STContent>`)
		w(`</Routine>`)
	} else {
		w(`<Routine Name="%s" Type="RLL">`, attr(o.Routine))
		w(`<RLLContent>`)
		for i, r := range lw.rungs {
			w(`<Rung Number="%d" Type="N">`, i)
			if r.Comment != "" {
				w(`<Comment>`)
				w(`%s`, cdata(r.Comment))
				w(`</Comment>`)
			}
			w(`<Text>`)
			w(`%s`, cdata(r.Text+";"))
			w(`</Text>`)
			w(`</Rung>`)
		}
		w(`</RLLContent>`)
		w(`</Routine>`)
	}
	w(`</Routines>`)
	w(`</Program>`)
	if len(lw.sideRungs) > 0 {
		w(`<Program Name="%s" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">`, SideProgram)
		w(`<Description>`)
		w(`%s`, cdata("nautilus side code: testing, verification and metrics. Generated; not part of the plant logic."))
		w(`</Description>`)
		w(`<Tags/>`)
		w(`<Routines>`)
		w(`<Routine Name="MainRoutine" Type="RLL">`)
		w(`<RLLContent>`)
		for i, r := range lw.sideRungs {
			w(`<Rung Number="%d" Type="N">`, i)
			if r.Comment != "" {
				w(`<Comment>`)
				w(`%s`, cdata(r.Comment))
				w(`</Comment>`)
			}
			w(`<Text>`)
			w(`%s`, cdata(r.Text+";"))
			w(`</Text>`)
			w(`</Rung>`)
		}
		w(`</RLLContent>`)
		w(`</Routine>`)
		w(`</Routines>`)
		w(`</Program>`)
	}
	w(`</Programs>`)
	w(`<Tasks>`)
	if o.PeriodMs > 0 {
		w(`<Task Name="%s" Type="PERIODIC" Rate="%d" Priority="10" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">`, attr(o.Task), o.PeriodMs)
	} else {
		w(`<Task Name="%s" Type="CONTINUOUS" Priority="10" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">`, attr(o.Task))
	}
	w(`<ScheduledPrograms>`)
	w(`<ScheduledProgram Name="%s"/>`, attr(o.Program))
	if len(lw.sideRungs) > 0 {
		w(`<ScheduledProgram Name="%s"/>`, SideProgram)
	}
	w(`</ScheduledPrograms>`)
	w(`</Task>`)
	w(`</Tasks>`)
	w(`<CST MasterID="0"/>`)
	w(`<WallClockTime LocalTimeAdjustment="0" TimeZone="0"/>`)
	w(`<Trends/>`)
	w(`<TimeSynchronize Priority1="128" Priority2="128" PTPEnable="false"/>`)
	w(`<EthernetPorts>`)
	for i, label := range fam.EthernetLabels {
		w(`<EthernetPort Port="%d" Label="%s" PortEnabled="true"/>`, i+1, label)
	}
	w(`</EthernetPorts>`)
	// The hardware configuration's own, as the file has it; else Logix
	// Designer's default for the family.
	switch {
	case o.Hardware != nil && strings.TrimSpace(o.Hardware.EthernetNetwork) != "":
		w("%s", strings.ReplaceAll(strings.TrimSpace(o.Hardware.EthernetNetwork), "\r\n", "\n"))
	case fam.EthernetNetwork:
		w(ethernetNetwork)
	}
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return []byte(b.String())
}

func emitTags(b *strings.Builder, tags []tagDef, k *keeper) {
	if len(tags) == 0 {
		b.WriteString("<Tags/>\n")
		return
	}
	b.WriteString("<Tags>\n")
	for _, t := range tags {
		k.emit(b, t)
	}
	b.WriteString("</Tags>\n")
}

// emitTag writes one tag element as the project states it.
func emitTag(b *strings.Builder, t tagDef) {
	w := func(format string, a ...any) {
		fmt.Fprintf(b, format, a...)
		b.WriteByte('\n')
	}
	if t.Alias != "" {
		// A Logix alias tag: the manifest's hardware binding. No data of
		// its own; its value is the aliased operand's.
		w(`<Tag Name="%s" TagType="Alias" Radix="%s" AliasFor="%s" ExternalAccess="%s"%s>`, attr(t.Name), orRadix(t, radixOrDecimal(t.DataType)), attr(t.Alias), extOf(t), dxidOf(t))
		if t.Desc != "" {
			w(`<Description>`)
			w(`%s`, cdata(t.Desc))
			w(`</Description>`)
		}
		w(`</Tag>`)
		return
	}
	if t.DataType == "MESSAGE" {
		// A READ or WRITE instance (msg.go): its parameters, no value.
		w(`<Tag Name="%s" TagType="Base" DataType="MESSAGE" ExternalAccess="%s">`, attr(t.Name), extOf(t))
		if t.Desc != "" {
			w(`<Description>`)
			w(`%s`, cdata(t.Desc))
			w(`</Description>`)
		}
		if m := t.Message; m != nil && !t.noData {
			w(`<Data Format="Message">`)
			if m.Raw != "" {
				w(`%s`, m.Raw)
				w(`</Data>`)
				w(`</Tag>`)
				return
			}
			cache := ""
			if m.Cache != "" {
				cache = fmt.Sprintf(` CacheConnections="%s"`, attr(m.Cache))
			}
			w(`<MessageParameters MessageType="%s" RemoteElement="%s" RequestedLength="%s" ConnectedFlag="%s" ConnectionPath="%s" CommTypeCode="0" LocalIndex="0" LocalElement="%s"%s/>`,
				attr(m.Type), attr(m.Remote), m.Length, attr(m.Connected), attr(m.Path), attr(m.Local), cache)
			w(`</Data>`)
		}
		w(`</Tag>`)
		return
	}
	radix := radixOf(t.DataType)
	if t.AOI || t.Str {
		// An Add-On Instruction instance is a structure: a Radix on
		// it makes the importer drop the tag (with a warning, not an
		// error), and the build then fails on the undefined tag.
		radix = ""
	}
	// dv is the tag as its Decorated data shows it: in the carried radix
	// (a Hex DINT reads 16#0000_00ff, as Studio exports it). The L5K data
	// beside it stays decimal, as Studio writes it.
	dv := t
	if radix != "" && t.radixOv != "" {
		radix = t.radixOv
		dv.Value = spellInRadix(t.DataType, radix, decoratedValue(t))
		if t.Dim > 0 {
			el := make([]string, t.Dim)
			for i := range el {
				el[i] = spellInRadix(t.DataType, radix, t.elem(i))
			}
			dv.Elems = el
		}
	}
	dims := ""
	if t.Dim > 0 {
		dims = fmt.Sprintf(` Dimensions="%d"`, t.Dim)
	}
	if t.Struct != nil {
		w(`<Tag Name="%s" TagType="Base" DataType="%s"%s Constant="%t" ExternalAccess="%s">`, attr(t.Name), t.DataType, dims, t.Constant, extOf(t))
		if t.Desc != "" {
			w(`<Description>`)
			w(`%s`, cdata(t.Desc))
			w(`</Description>`)
		}
		if t.noData {
			w(`</Tag>`)
			return
		}
		// Decorated only: the L5K spelling of a structure packs its
		// BOOLs into hidden host bytes in layout order, and the
		// Decorated form is the one the importer reads.
		w(`<Data Format="Decorated">`)
		if t.Dim > 0 {
			w(`<Array DataType="%s" Dimensions="%d">`, t.DataType, t.Dim)
			for i := 0; i < t.Dim; i++ {
				w(`<Element Index="[%d]">`, i)
				w(`<Structure DataType="%s">`, t.DataType)
				structValue(t.Struct, listAt(initList(t.Init), i), t.Struct.Start, w)
				w(`</Structure>`)
				w(`</Element>`)
			}
			w(`</Array>`)
		} else {
			w(`<Structure DataType="%s">`, t.DataType)
			structValue(t.Struct, t.Init, t.Struct.Start, w)
			w(`</Structure>`)
		}
		w(`</Data>`)
		w(`</Tag>`)
		return
	}
	if radix != "" {
		w(`<Tag Name="%s" TagType="Base" DataType="%s"%s Radix="%s" Constant="%t" ExternalAccess="%s">`, attr(t.Name), t.DataType, dims, orRadix(t, radix), t.Constant, extOf(t))
	} else {
		w(`<Tag Name="%s" TagType="Base" DataType="%s"%s Constant="%t" ExternalAccess="%s">`, attr(t.Name), t.DataType, dims, t.Constant, extOf(t))
	}
	if t.Desc != "" {
		w(`<Description>`)
		w(`%s`, cdata(t.Desc))
		w(`</Description>`)
	}
	if t.AOI && t.AOIData != nil {
		// Decorated only, as for a structure: the L5K form packs the
		// block's locals too, in the SDK's layout.
		w(`<Data Format="Decorated">`)
		writeAOIStructure(w, t.DataType, t.AOIData)
		w(`</Data>`)
		w(`</Tag>`)
		return
	}
	if t.Str && t.StrText != "" && !t.noData {
		// The String form alone: on a full download and both partial
		// imports Studio keeps it, and it wins over the L5K form when
		// both are given (measured on an emulator, #1842).
		w(`<Data Format="String" Length="%d">`, len(t.StrText))
		w(`%s`, cdata(logixStringLit(t.StrText)))
		w(`</Data>`)
		w(`</Tag>`)
		return
	}
	if strings.HasPrefix(t.DataType, "FBD_") || t.AOI || t.noData || t.Str {
		// No initial data: the structure's layout is the SDK's (or,
		// online, the controller's value stands).
		w(`</Tag>`)
		return
	}
	w(`<Data Format="L5K">`)
	w(`%s`, cdata(l5kValue(t)))
	w(`</Data>`)
	w(`<Data Format="Decorated">`)
	switch {
	case (t.DataType == "TIMER" || t.DataType == "COUNTER") && t.Dim > 0:
		blockArray(t, w)
	case t.DataType == "TIMER":
		w(`<Structure DataType="TIMER">`)
		w(`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`, t.Preset)
		timerMembers(t, w)
		w(`</Structure>`)
	case t.DataType == "COUNTER":
		w(`<Structure DataType="COUNTER">`)
		w(`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`, t.Preset)
		w(`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>`)
		for _, m := range []string{"CU", "CD", "DN", "OV", "UN"} {
			w(`<DataValueMember Name="%s" DataType="BOOL" Value="0"/>`, m)
		}
		w(`</Structure>`)
	case t.Dim > 0:
		w(`<Array DataType="%s" Dimensions="%d" Radix="%s">`, t.DataType, t.Dim, radix)
		for i := 0; i < t.Dim; i++ {
			w(`<Element Index="[%d]" Value="%s"/>`, i, dv.elem(i))
		}
		w(`</Array>`)
	default:
		w(`<DataValue DataType="%s" Radix="%s" Value="%s"/>`, t.DataType, radix, decoratedValue(dv))
	}
	w(`</Data>`)
	w(`</Tag>`)
}

func radixOf(dt string) string {
	switch dt {
	case "REAL", "LREAL":
		return "Float"
	case "TIMER", "COUNTER", "FBD_TIMER", "FBD_COUNTER":
		return ""
	default:
		return "Decimal"
	}
}

// initList is an array tag's manifest init: its elements' values.
func initList(v any) []any {
	l, _ := v.([]any)
	return l
}

func zeroOf(dt string) string {
	switch dt {
	case "REAL", "LREAL":
		return "0.0"
	default:
		return "0"
	}
}

// elem is an array element's initial value in Logix spelling.
func (t tagDef) elem(i int) string {
	if i < len(t.Elems) && t.Elems[i] != "" {
		return t.Elems[i]
	}
	return zeroOf(t.DataType)
}

func decoratedValue(t tagDef) string {
	if t.Value == "" {
		return zeroOf(t.DataType)
	}
	return t.Value
}

// l5kValue is the L5K spelling of the tag's value: the exporter writes
// every value twice, and an importer may read either.
func l5kValue(t tagDef) string {
	switch t.DataType {
	case "TIMER", "COUNTER":
		if t.Dim > 0 {
			elems := make([]string, t.Dim)
			for i := range elems {
				elems[i] = fmt.Sprintf("[0,%d,0]", t.Presets[i])
			}
			return "[" + strings.Join(elems, ",") + "]"
		}
		if t.DataType == "TIMER" && t.Timer != nil {
			return fmt.Sprintf("[%d,%d,%d]", t.Timer.word(), t.Preset, t.Timer.Acc)
		}
		return fmt.Sprintf("[0,%d,0]", t.Preset)
	}
	one := func() string {
		switch t.DataType {
		case "REAL", "LREAL":
			f := 0.0
			if t.Value != "" {
				f, _ = strconv.ParseFloat(t.Value, 64)
			}
			return l5kReal(f)
		default:
			if t.Value == "" {
				return "0"
			}
			return t.Value
		}
	}
	if t.Dim == 0 {
		return one()
	}
	if t.DataType == "BOOL" {
		// L5K packs a BOOL array into 32-bit words: BOOL[32] with
		// element 3 set is [8].
		words := make([]int32, (t.Dim+31)/32)
		for i, e := range t.Elems {
			if e == "1" && i < t.Dim {
				words[i/32] |= int32(uint32(1) << (i % 32))
			}
		}
		out := make([]string, len(words))
		for i, w := range words {
			out[i] = strconv.FormatInt(int64(w), 10)
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	elems := make([]string, t.Dim)
	for i := range elems {
		switch {
		case i >= len(t.Elems) || t.Elems[i] == "":
			elems[i] = l5kZero(t.DataType)
		case t.DataType == "REAL" || t.DataType == "LREAL":
			f, _ := strconv.ParseFloat(t.Elems[i], 64)
			elems[i] = l5kReal(f)
		default:
			elems[i] = t.Elems[i]
		}
	}
	return "[" + strings.Join(elems, ",") + "]"
}

func l5kZero(dt string) string {
	if dt == "REAL" || dt == "LREAL" {
		return l5kReal(0)
	}
	return "0"
}

// l5kReal is the exporter's float spelling: 8 decimals and a three-digit
// signed exponent (8.50000000e+001).
func l5kReal(f float64) string { return expReal(f, 8) }

// expReal is l5kReal at a digit count: Studio writes 8 decimals for a REAL
// and 16 for an LREAL, so an LREAL keeps its precision.
func expReal(f float64, digits int) string {
	s := strconv.FormatFloat(f, 'e', digits, 64)
	i := strings.LastIndexAny(s, "+-")
	exp := s[i+1:]
	for len(exp) < 3 {
		exp = "0" + exp
	}
	return s[:i+1] + exp
}

func attr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

// cdata wraps text for a CDATA section; a literal "]]>" is split across
// two sections so it cannot end the block early.
func cdata(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>"
}

// WriteRungs lowers ladder source to a Rung-target partial export: the
// shape the SDK's import-rungs takes, and what an online edit sends to a
// running controller. Every rung is Use="Target"; the tags the rungs name
// ride along as Use="Context", exactly as Logix exports them, so the
// importer can resolve operands without creating anything. New tags are
// not an online edit's to create — a program whose tag set changed needs
// a download, which deploy decides by comparing tag sets.
func WriteRungs(src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src); err != nil {
		return nil, nil, err
	}
	if err := errUploadNotFBD(opts); err != nil {
		return nil, nil, err
	}
	m, err := ld.Graph(src, opts.Libs...)
	if err != nil {
		return nil, nil, err
	}
	if m.Name == "" {
		return nil, nil, fmt.Errorf("logix writer: source declares no PROGRAM")
	}
	opts = opts.withDefaults(m.Name)
	lw := lowerSrc(m, src, opts)
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	return emitRungs(lw, opts), nil, nil
}

func emitRungs(lw *lowered, o Options) []byte {
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetType="Rung" TargetCount="%d" ContainsContext="true" ExportDate="%s" ExportOptions="References NoRawData L5KData DecoratedData Context ProductDefinedTypes RoutineLabels AliasExtras IOTags NoStringData ForceProtectedEncoding AllProjDocTrans">`,
		attr(o.SoftwareRevision), len(lw.rungs), attr(o.ExportDate))
	w(`<Controller Use="Context" Name="%s">`, attr(o.Controller))
	emitContextTypes(w, lw)
	if len(lw.ctrlTags) > 0 {
		emitContextTags(&b, onlineTags(lw.ctrlTags), nil)
	}
	w(`<Programs Use="Context">`)
	w(`<Program Use="Context" Name="%s">`, attr(o.Program))
	if len(lw.progTags) > 0 {
		emitContextTags(&b, onlineTags(lw.progTags), nil)
	}
	w(`<Routines Use="Context">`)
	w(`<Routine Use="Context" Name="%s">`, attr(o.Routine))
	w(`<RLLContent Use="Context">`)
	for i, r := range lw.rungs {
		w(`<Rung Use="Target" Number="%d" Type="N">`, i)
		if r.Comment != "" {
			w(`<Comment>`)
			w(`%s`, cdata(r.Comment))
			w(`</Comment>`)
		}
		w(`<Text>`)
		w(`%s`, cdata(r.Text+";"))
		w(`</Text>`)
		w(`</Rung>`)
	}
	w(`</RLLContent>`)
	w(`</Routine>`)
	w(`</Routines>`)
	w(`</Program>`)
	w(`</Programs>`)
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return []byte(b.String())
}

// onlineTags is a tag list as an online edit's partial carries it: every
// tag without its data. Each tag it names is on the controller already,
// and the value there is the plant's: Studio ignores a context tag's data
// on an online import (measured on Echo, 2026-12-02), and logix/deploy
// refuses an online partial that carries any. The one exception is a new
// program tag a recorded project's plan makes, whose element logix/deploy
// puts in whole (onlinetag.go).
func onlineTags(tags []tagDef) []tagDef {
	out := make([]tagDef, len(tags))
	for i, t := range tags {
		t.AOIData = nil
		t.noData = true
		out[i] = t
	}
	return out
}

// emitContextTags writes a tag list marked Use="Context": the exporter's
// form for tags a partial export references but does not carry.
func emitContextTags(b *strings.Builder, tags []tagDef, k *keeper) {
	var inner strings.Builder
	emitTags(&inner, tags, k)
	s := strings.Replace(inner.String(), "<Tags>", `<Tags Use="Context">`, 1)
	b.WriteString(s)
}

// usedTypes lists the atomic types the tags use, sorted, for the partial
// export's DataTypes context.
// emitContextTypes lists the data types an online edit's tags use, as
// context: a string type in the StringFamily, the project's own (STRING12)
// as a User type, whether a tag or a structure member uses it (#1842: an
// online edit of a routine using one is not measured on a controller).
func emitContextTypes(w func(string, ...any), lw *lowered) {
	w(`<DataTypes Use="Context">`)
	listed := map[string]bool{}
	for _, dt := range usedTypes(lw) {
		listed[strings.ToLower(dt)] = true
		switch name, isStr := lw.stringType(dt); {
		case isStr && name == "STRING":
			w(`<DataType Name="STRING" Family="StringFamily" Class="ProductDefined"/>`)
		case isStr:
			w(`<DataType Name="%s" Family="StringFamily" Class="User"/>`, attr(name))
		default:
			w(`<DataType Name="%s" Family="NoFamily" Class="ProductDefined"/>`, dt)
		}
	}
	for _, name := range sortedKeys(lw.usedStrNames()) {
		if !listed[strings.ToLower(name)] {
			w(`<DataType Name="%s" Family="StringFamily" Class="User"/>`, attr(name))
		}
	}
	for _, u := range lw.usedTypesInOrder() {
		w(`<DataType Name="%s" Family="NoFamily" Class="User"/>`, attr(u.Name))
	}
	w(`</DataTypes>`)
}

func usedTypes(lw *lowered) []string {
	seen := map[string]bool{}
	for _, t := range append(append([]tagDef{}, lw.ctrlTags...), lw.progTags...) {
		if t.Struct == nil {
			seen[t.DataType] = true
		}
	}
	return sortedKeys(seen)
}

// WriteRoutine lowers a program to a Routine-target partial export: the
// routine alone, with the tags it names as context — what an online
// import of a whole routine (partial-import-with-target) takes. It is
// the ST routine's online-edit form; ladder uses WriteRungs, the finer
// rung import, and this works for ladder too.
func WriteRoutine(path, src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src); err != nil {
		return nil, nil, err
	}
	var lw *lowered
	var err error
	switch Language(path) {
	case "fbd":
		return writeFBDRoutine(src, opts)
	case "st":
		if err := errUploadNotFBD(opts); err != nil {
			return nil, nil, err
		}
		lw, err = lowerST(src, opts)
	case "ld":
		if err := errUploadNotFBD(opts); err != nil {
			return nil, nil, err
		}
		m, gerr := ld.Graph(src, opts.Libs...)
		if gerr != nil {
			return nil, nil, gerr
		}
		if m.Name == "" {
			return nil, nil, fmt.Errorf("logix writer: source declares no PROGRAM")
		}
		lw = lowerSrc(m, src, opts.withDefaults(m.Name))
		lw.opts = opts.withDefaults(m.Name)
	default:
		return nil, nil, fmt.Errorf("%s: only ladder (.ld), structured text (.st) and function block diagram (.fbd) routines are in the Logix subset", path)
	}
	if err != nil {
		return nil, nil, err
	}
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	o := lw.opts
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	sub := "RLL"
	if lw.st {
		sub = "ST"
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetName="%s" TargetType="Routine" TargetSubType="%s" ContainsContext="true" ExportDate="%s" ExportOptions="References NoRawData L5KData DecoratedData Context ProductDefinedTypes IOTags Dependencies ForceProtectedEncoding AllProjDocTrans">`,
		attr(o.SoftwareRevision), attr(o.Routine), sub, attr(o.ExportDate))
	w(`<Controller Use="Context" Name="%s">`, attr(o.Controller))
	emitContextTypes(w, lw)
	if len(lw.ctrlTags) > 0 {
		emitContextTags(&b, onlineTags(lw.ctrlTags), nil)
	}
	w(`<Programs Use="Context">`)
	w(`<Program Use="Context" Name="%s">`, attr(o.Program))
	if len(lw.progTags) > 0 {
		emitContextTags(&b, onlineTags(lw.progTags), nil)
	}
	w(`<Routines Use="Context">`)
	if lw.st {
		w(`<Routine Use="Target" Name="%s" Type="ST">`, attr(o.Routine))
		w(`<STContent>`)
		for i, line := range lw.stLines {
			w(`<Line Number="%d">`, i)
			w(`%s`, cdata(line))
			w(`</Line>`)
		}
		w(`</STContent>`)
	} else {
		w(`<Routine Use="Target" Name="%s" Type="RLL">`, attr(o.Routine))
		w(`<RLLContent>`)
		for i, r := range lw.rungs {
			w(`<Rung Number="%d" Type="N">`, i)
			if r.Comment != "" {
				w(`<Comment>`)
				w(`%s`, cdata(r.Comment))
				w(`</Comment>`)
			}
			w(`<Text>`)
			w(`%s`, cdata(r.Text+";"))
			w(`</Text>`)
			w(`</Rung>`)
		}
		w(`</RLLContent>`)
	}
	w(`</Routine>`)
	w(`</Routines>`)
	w(`</Program>`)
	w(`</Programs>`)
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return []byte(b.String()), nil, nil
}

// emitAOIs writes the Add-On Instruction definitions the program uses,
// in first-use order, then the ones no program uses as the controller had
// them (Options.Definitions). EnableIn and EnableOut are the two parameters every
// AOI carries; the block's inputs are Required so a call binds them as
// operands, its outputs are read from the instance.
func emitAOIs(b *strings.Builder, lw *lowered, o Options) {
	carried := o.Definitions.section(true)
	if len(lw.aoiOrder) == 0 && carried == "" {
		b.WriteString("<AddOnInstructionDefinitions/>\n")
		return
	}
	w := func(format string, a ...any) {
		fmt.Fprintf(b, format, a...)
		b.WriteByte('\n')
	}
	w(`<AddOnInstructionDefinitions>`)
	for _, a := range lw.aoiOrder {
		if d, ok := o.Definitions.insteadOf(a.Name); ok {
			// The controller's own element in the place of this one: the two
			// differ only in default data its packed L5K form alone holds.
			w(`%s`, strings.ReplaceAll(strings.TrimSpace(d.XML), "\r\n", "\n"))
			if o.Warn != nil {
				o.Warn(d.Name + " goes back as the controller had it, not from its source: the two differ only in default data the controller keeps in its packed L5K form, which the source cannot state (" + o.Definitions.File + ")")
			}
			continue
		}
		class, rev, vendor := orDefault(a.class, "Standard"), orDefault(a.revision, "1.0"), a.vendor
		vendorAttr := fmt.Sprintf(` Vendor="%s"`, attr(vendor))
		if !a.vendorSet && a.vendor == "" { // no @logix vendor: the attribute is not written
			vendorAttr = ""
		}
		classAttr := fmt.Sprintf(` Class="%s"`, attr(class))
		if class == "none" { // @logix class: none: the export carried no Class
			classAttr = ""
		}
		// An imported definition states its header (all five keys, an empty
		// one for an attribute the export did not have): that is written as
		// stated, an absent attribute left out. A block authored here has
		// the writer's own.
		hd := func(key, name, val, def string) string {
			stated := false
			for _, k := range a.header.Keys {
				stated = stated || k == key
			}
			if !stated {
				val = def
			}
			if val == "" {
				return ""
			}
			return fmt.Sprintf(` %s="%s"`, name, attr(val))
		}
		w(`<AddOnInstructionDefinition Name="%s"%s Revision="%s"%s ExecutePrescan="false" ExecutePostscan="false" ExecuteEnableInFalse="false"%s%s%s%s%s>`, attr(a.Name), classAttr, attr(rev), vendorAttr,
			hd("created-date", "CreatedDate", a.header.CreatedDate, "2026-01-01T00:00:00.000Z"), hd("created-by", "CreatedBy", a.header.CreatedBy, "nautilus"),
			hd("edited-date", "EditedDate", a.header.EditedDate, "2026-01-01T00:00:00.000Z"), hd("edited-by", "EditedBy", a.header.EditedBy, "nautilus"),
			hd("software-revision", "SoftwareRevision", a.header.SoftwareRev, "v"+o.SoftwareRevision))
		switch {
		case !a.header.DescriptionSet:
			w(`<Description>`)
			w(`%s`, cdata("nautilus FUNCTION_BLOCK "+a.Name+", generated"))
			w(`</Description>`)
		case a.header.Description != "": // stated empty: the export had none
			w(`<Description>`)
			w(`%s`, cdata(a.header.Description))
			w(`</Description>`)
		}
		w(`<Parameters>`)
		// Required and Visible are the SDK's own on these two; it warns
		// that it ignores them when written.
		w(`<Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" ExternalAccess="Read Only">`)
		w(`<Description>`)
		w(`%s`, cdata("Enable Input - System Defined Parameter"))
		w(`</Description>`)
		w(`</Parameter>`)
		w(`<Parameter Name="EnableOut" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" ExternalAccess="Read Only">`)
		w(`<Description>`)
		w(`%s`, cdata("Enable Output - System Defined Parameter"))
		w(`</Description>`)
		w(`</Parameter>`)
		for _, p := range a.Params {
			dims := ""
			if p.Dim > 0 {
				dims = fmt.Sprintf(` Dimensions="%d"`, p.Dim)
			}
			prx := radixOf(p.DataType)
			if p.radixOv != "" {
				prx = attr(p.radixOv)
			}
			pext := func(def string) string {
				if p.ext != "" {
					return attr(p.ext)
				}
				return def
			}
			pflag := func(v *bool, def bool) bool {
				if v != nil {
					return *v
				}
				return def
			}
			switch p.Usage {
			case "Input", "Output":
				req, ext := true, "Read/Write"
				if p.Usage == "Output" {
					req, ext = false, "Read Only"
				}
				w(`<Parameter Name="%s" TagType="Base" DataType="%s"%s Usage="%s" Radix="%s" Required="%t" Visible="%t" ExternalAccess="%s">`, attr(p.Name), p.DataType, dims, p.Usage, prx, pflag(p.required, req), pflag(p.visible, true), pext(ext))
				emitDescription(w, p.Desc)
				def := paramDefault(p)
				w(`<DefaultData Format="L5K">`)
				w(`%s`, cdata(l5kScalar(p.DataType, def)))
				w(`</DefaultData>`)
				w(`<DefaultData Format="Decorated">`)
				w(`<DataValue DataType="%s" Radix="%s" Value="%s"/>`, p.DataType, prx, spellInRadix(p.DataType, p.radixOv, def))
				w(`</DefaultData>`)
				w(`</Parameter>`)
			case "InOut":
				if p.Desc != "" {
					w(`<Parameter Name="%s" TagType="Base" DataType="%s"%s Usage="InOut" Required="%t" Visible="%t"%s>`, attr(p.Name), p.DataType, dims, pflag(p.required, true), pflag(p.visible, true), inOutExt(p))
					emitDescription(w, p.Desc)
					w(`</Parameter>`)
					break
				}
				w(`<Parameter Name="%s" TagType="Base" DataType="%s"%s Usage="InOut" Required="%t" Visible="%t"%s/>`, attr(p.Name), p.DataType, dims, pflag(p.required, true), pflag(p.visible, true), inOutExt(p))
			}
		}
		w(`</Parameters>`)
		if len(a.Locals) == 0 {
			w(`<LocalTags/>`)
		} else {
			w(`<LocalTags>`)
			for _, t := range a.Locals {
				emitLocalTag(b, t)
			}
			w(`</LocalTags>`)
		}
		w(`<Routines>`)
		if a.ST {
			w(`<Routine Name="Logic" Type="ST">`)
			w(`<STContent>`)
			for i, line := range a.Lines {
				w(`<Line Number="%d">`, i)
				w(`%s`, cdata(line))
				w(`</Line>`)
			}
			w(`</STContent>`)
		} else {
			w(`<Routine Name="Logic" Type="RLL">`)
			w(`<RLLContent>`)
			for i, r := range a.Rungs {
				w(`<Rung Number="%d" Type="N">`, i)
				if r.Comment != "" {
					w(`<Comment>`)
					w(`%s`, cdata(r.Comment))
					w(`</Comment>`)
				}
				w(`<Text>`)
				w(`%s`, cdata(r.Text+";"))
				w(`</Text>`)
				w(`</Rung>`)
			}
			w(`</RLLContent>`)
		}
		w(`</Routine>`)
		w(`</Routines>`)
		w(`</AddOnInstructionDefinition>`)
	}
	b.WriteString(carried)
	w(`</AddOnInstructionDefinitions>`)
}

// emitLocalTag writes one AOI local: a tag with DefaultData.
func emitLocalTag(b *strings.Builder, t tagDef) {
	w := func(format string, a ...any) {
		fmt.Fprintf(b, format, a...)
		b.WriteByte('\n')
	}
	radix := radixOf(t.DataType)
	if t.AOI || t.Str {
		radix = "" // a structure; see emitTags
	}
	ext := "None" // a local is private to the block unless its pragma says otherwise
	if t.ext != "" {
		ext = attr(t.ext)
	}
	dv := t
	if radix != "" && t.radixOv != "" {
		radix = t.radixOv
		dv.Value = spellInRadix(t.DataType, radix, decoratedValue(t))
	}
	dims := ""
	if t.Dim > 0 {
		dims = fmt.Sprintf(` Dimensions="%d"`, t.Dim)
	}
	if radix != "" {
		w(`<LocalTag Name="%s" DataType="%s"%s Radix="%s" ExternalAccess="%s">`, attr(t.Name), t.DataType, dims, orRadix(t, radix), ext)
	} else {
		w(`<LocalTag Name="%s" DataType="%s"%s ExternalAccess="%s">`, attr(t.Name), t.DataType, dims, ext)
	}
	emitDescription(w, t.Desc)
	if t.AOI && t.AOIData != nil {
		w(`<DefaultData Format="Decorated">`)
		writeAOIStructure(w, t.DataType, t.AOIData)
		w(`</DefaultData>`)
		w(`</LocalTag>`)
		return
	}
	if strings.HasPrefix(t.DataType, "FBD_") || t.AOI || t.Str {
		w(`</LocalTag>`)
		return
	}
	w(`<DefaultData Format="L5K">`)
	w(`%s`, cdata(l5kValue(t)))
	w(`</DefaultData>`)
	w(`<DefaultData Format="Decorated">`)
	switch {
	case (t.DataType == "TIMER" || t.DataType == "COUNTER") && t.Dim > 0:
		// An array of them: one element each, as a tag's (#1699: a single
		// structure here read as one preset against the controller's
		// array of them).
		blockArray(t, w)
	case t.DataType == "TIMER":
		w(`<Structure DataType="TIMER">`)
		w(`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`, t.Preset)
		timerMembers(t, w)
		w(`</Structure>`)
	case t.DataType == "COUNTER":
		w(`<Structure DataType="COUNTER">`)
		w(`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`, t.Preset)
		w(`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>`)
		for _, m := range []string{"CU", "CD", "DN", "OV", "UN"} {
			w(`<DataValueMember Name="%s" DataType="BOOL" Value="0"/>`, m)
		}
		w(`</Structure>`)
	case t.Struct != nil:
		w(`<Structure DataType="%s">`, t.DataType)
		structValue(t.Struct, t.Init, t.Struct.Start, w)
		w(`</Structure>`)
	case t.Dim > 0:
		w(`<Array DataType="%s" Dimensions="%d" Radix="%s">`, t.DataType, t.Dim, radix)
		for i := 0; i < t.Dim; i++ {
			w(`<Element Index="[%d]" Value="%s"/>`, i, spellInRadix(t.DataType, radix, zeroOf(t.DataType)))
		}
		w(`</Array>`)
	default:
		w(`<DataValue DataType="%s" Radix="%s" Value="%s"/>`, t.DataType, radix, decoratedValue(dv))
	}
	w(`</DefaultData>`)
	w(`</LocalTag>`)
}

// blockArray writes an array of TIMER or COUNTER as Decorated data: each
// element's preset, its accumulator and status bits at zero.
func blockArray(t tagDef, w func(string, ...any)) {
	w(`<Array DataType="%s" Dimensions="%d">`, t.DataType, t.Dim)
	for i := 0; i < t.Dim; i++ {
		w(`<Element Index="[%d]">`, i)
		w(`<Structure DataType="%s">`, t.DataType)
		w(`<DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/>`, t.Presets[i])
		w(`<DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/>`)
		members := []string{"EN", "TT", "DN"}
		if t.DataType == "COUNTER" {
			members = []string{"CU", "CD", "DN", "OV", "UN"}
		}
		for _, m := range members {
			w(`<DataValueMember Name="%s" DataType="BOOL" Value="0"/>`, m)
		}
		w(`</Structure>`)
		w(`</Element>`)
	}
	w(`</Array>`)
}

// lowerAny lowers a program in whichever language its path says.
func lowerAny(path, src string, opts Options) (*lowered, error) {
	if err := errUploadNotFBD(opts); err != nil {
		return nil, err
	}
	switch Language(path) {
	case "st":
		return lowerST(src, opts)
	case "ld":
		m, err := ld.Graph(src, opts.Libs...)
		if err != nil {
			return nil, err
		}
		if m.Name == "" {
			return nil, fmt.Errorf("logix writer: source declares no PROGRAM")
		}
		return lowerSrc(m, src, opts.withDefaults(m.Name)), nil
	}
	return nil, fmt.Errorf("%s: only ladder (.ld) and structured text (.st) programs are in the Logix subset", path)
}

// UsesAOIs reports whether a program instantiates user blocks, which
// the SDK will only take into an existing project (partial import), not
// as part of a whole-project import. deploy builds such a project in two
// steps: WriteSkeleton, then WriteProgramPartial imported into it.
func UsesAOIs(path, src string, opts Options) bool {
	lw, err := lowerAny(path, src, opts)
	return err == nil && len(lw.diags) == 0 && len(lw.aoiOrder) > 0
}

// WriteSkeleton is the whole project with the program emptied: controller,
// types, Add-On Instructions, controller tags, task and side code, and the
// program as a placeholder (no tags, a NOP routine) for the partial import
// to overwrite.
func WriteSkeleton(path, src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src, opts.Libs...); err != nil {
		return nil, nil, err
	}
	lw, err := lowerAny(path, src, opts)
	if err != nil {
		return nil, nil, err
	}
	lw.refuseUnsendable()
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	if err := errControllerAttrs(lw.opts); err != nil {
		return nil, nil, err
	}
	lw.progTags = nil
	lw.st = false
	lw.rungs = []rungOut{{Text: "NOP()", Comment: "placeholder: the program is imported over this"}}
	return emit(lw, lw.opts), nil, nil
}

// WriteProgramPartial is the program alone — its tags and its routine —
// as a Program-target partial export, with the controller tags as context.
func WriteProgramPartial(path, src string, opts Options) ([]byte, []Diag, error) {
	if err := refuseIncomplete(src, opts.Libs...); err != nil {
		return nil, nil, err
	}
	lw, err := lowerAny(path, src, opts)
	if err != nil {
		return nil, nil, err
	}
	if len(lw.diags) > 0 {
		return nil, lw.diags, nil
	}
	o := lw.opts
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="%s" TargetName="%s" TargetType="Program" ContainsContext="true" ExportDate="%s" ExportOptions="References NoRawData L5KData DecoratedData Context Dependencies ForceProtectedEncoding AllProjDocTrans">`,
		attr(o.SoftwareRevision), attr(o.Program), attr(o.ExportDate))
	w(`<Controller Use="Context" Name="%s">`, attr(o.Controller))
	if len(lw.ctrlTags) > 0 {
		// The same data as the skeleton sends for a kept tag: a context
		// tag's data must not disagree with the project the program goes
		// into.
		emitContextTags(&b, lw.ctrlTags, lw.keeper())
	}
	w(`<Programs Use="Context">`)
	w(`<Program Use="Target" Name="%s" TestEdits="false" MainRoutineName="%s" Disabled="false" UseAsFolder="false">`, attr(o.Program), attr(o.Routine))
	emitTags(&b, lw.progTags, lw.keeper())
	w(`<Routines>`)
	if lw.st {
		w(`<Routine Name="%s" Type="ST">`, attr(o.Routine))
		w(`<STContent>`)
		for i, line := range lw.stLines {
			w(`<Line Number="%d">`, i)
			w(`%s`, cdata(line))
			w(`</Line>`)
		}
		w(`</STContent>`)
	} else {
		w(`<Routine Name="%s" Type="RLL">`, attr(o.Routine))
		w(`<RLLContent>`)
		for i, r := range lw.rungs {
			w(`<Rung Number="%d" Type="N">`, i)
			if r.Comment != "" {
				w(`<Comment>`)
				w(`%s`, cdata(r.Comment))
				w(`</Comment>`)
			}
			w(`<Text>`)
			w(`%s`, cdata(r.Text+";"))
			w(`</Text>`)
			w(`</Rung>`)
		}
		w(`</RLLContent>`)
	}
	w(`</Routine>`)
	w(`</Routines>`)
	w(`</Program>`)
	w(`</Programs>`)
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return []byte(b.String()), nil, nil
}

func radixOrDecimal(dt string) string {
	if r := radixOf(dt); r != "" {
		return r
	}
	return "Decimal"
}

// extOf is the tag's ExternalAccess: the one the manifest carried, else
// Logix's default.
// dxidOf is an alias tag's DataExchangeId attribute, where it carries one:
// after ExternalAccess, where Logix Designer's export has it.
func dxidOf(t tagDef) string {
	if t.dxid == "" {
		return ""
	}
	return ` DataExchangeId="` + attr(t.dxid) + `"`
}

func extOf(t tagDef) string {
	if t.ext != "" {
		return attr(t.ext)
	}
	return "Read/Write"
}

// orRadix is the tag's carried Radix where it has one to show, else def.
func orRadix(t tagDef, def string) string {
	if t.radixOv != "" {
		return attr(t.radixOv)
	}
	return def
}

// spellInRadix writes a scalar's value the way Studio exports a tag shown in
// that radix: 16#0000_00ff, 8#000_007, 2#0000_0101 (two's complement at the
// type's width, grouped from the right), and 1.50000000e+000 for Exponential.
// A value it cannot read, or a radix that spells like decimal, is returned
// as it is.
func spellInRadix(dt, radix, v string) string {
	if v == "" {
		return v
	}
	if radix == "Exponential" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return v
		}
		if strings.EqualFold(dt, "LREAL") {
			return expReal(f, 16)
		}
		return l5kReal(f)
	}
	var base, group int
	switch radix {
	case "Hex":
		base, group = 16, 4
	case "Octal":
		base, group = 8, 3
	case "Binary":
		base, group = 2, 4
	default:
		return v
	}
	bits := 0
	switch strings.ToUpper(dt) {
	case "SINT", "USINT":
		bits = 8
	case "INT", "UINT":
		bits = 16
	case "DINT", "UDINT":
		bits = 32
	case "LINT", "ULINT":
		bits = 64
	default:
		return v
	}
	n, ok := parseInt(v)
	if !ok {
		return v
	}
	u := uint64(n)
	if bits < 64 {
		u &= 1<<uint(bits) - 1
	}
	digits := strconv.FormatUint(u, base)
	per := map[int]int{16: 4, 8: 3, 2: 1}[base] // bits per digit
	width := (bits + per - 1) / per
	for len(digits) < width {
		digits = "0" + digits
	}
	var parts []string
	for len(digits) > group {
		parts = append([]string{digits[len(digits)-group:]}, parts...)
		digits = digits[:len(digits)-group]
	}
	parts = append([]string{digits}, parts...)
	return fmt.Sprintf("%d#%s", base, strings.Join(parts, "_"))
}

// inOutExt is an InOut parameter's ExternalAccess attribute: absent unless its
// pragma states one.
func inOutExt(p aoiParam) string {
	if p.ext == "" {
		return ""
	}
	return ` ExternalAccess="` + attr(p.ext) + `"`
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// generatedModules is the <Modules> section the writer generates when the
// project has no hardware configuration: the processor's Local module
// (lm, its family's ports) and, when embedded is set and the processor
// has one, its embedded Discrete_IO module. One element per line, the
// last ending in a newline.
func generatedModules(o Options, lm localModule, embedded bool) string {
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(`<Modules>`)
	w(`<Module Name="Local" CatalogNumber="%s" Vendor="1" ProductType="%s" ProductCode="%s" Major="%s" Minor="%s" ParentModule="Local" ParentModPortId="1" Inhibited="false" MajorFault="true">`,
		attr(o.ProcessorType), lm.ProductType, lm.ProductCode, attr(o.MajorRev), attr(o.MinorRev))
	w(`<EKey State="Disabled"/>`)
	w(`<Ports>`)
	w(`<Port Id="1" Address="0" Type="%s" Upstream="false">`, lm.Family.Backplane)
	w(`<Bus Size="%d"/>`, lm.BusSize)
	w(`</Port>`)
	for _, id := range lm.Family.EthernetPortIDs {
		w(`<Port Id="%d" Type="Ethernet" Upstream="false">`, id)
		w(`<Bus/>`)
		w(`</Port>`)
	}
	w(`</Ports>`)
	w(`</Module>`)
	if embedded && lm.EmbeddedMinor != "" {
		w(embeddedDiscreteIO, attr(o.MajorRev), lm.EmbeddedMinor)
	}
	w(`</Modules>`)
	return b.String()
}

// LocalOnlyModulesXML is the <Modules> section the writer generates for
// the processor at revision major.minor, its Local module only, without
// an embedded module: what naut logix import keeps as the hardware
// configuration of an export that has no <Modules> and whose processor
// has embedded I/O (HasEmbeddedIO), so that the project, like the export,
// has no Discrete_IO and the write warns (EmbeddedModuleWarning). A
// processor without a row gets the fallback, as the write would.
func LocalOnlyModulesXML(processor, major, minor string) string {
	o := Options{ProcessorType: processor, MajorRev: major, MinorRev: minor}.withDefaults("")
	lm, _ := localModuleFor(o.ProcessorType, o.MajorRev)
	return generatedModules(o, lm, false)
}

// emitDescription writes an element's <Description>, none for "".
func emitDescription(w func(string, ...any), desc string) {
	if desc == "" {
		return
	}
	w(`<Description>`)
	w(`%s`, cdata(desc))
	w(`</Description>`)
}
