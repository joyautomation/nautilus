package writer

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// An Add-On Instruction instance's data (#1661, #1656).
//
// A Logix AOI instance tag is a structure: EnableIn, EnableOut, then each
// Input and Output parameter by name (an InOut parameter is a reference
// and holds no data). nautilus starts an instance at its declaration's
// initializer, IEC structured initialization
// (`Scale : Scaler := (RawMax := 27648.0)`), and every parameter the
// initializer leaves out at its declared initial value, else its type's
// zero. aoiData is that rule in Logix's Decorated form, and the one place
// the writer computes it: the ladder/ST writer's instance tags (program,
// controller and AOI-local) and the FBD writer's context tags all use it.
//
// The Data a download writes is the instance's starting value; a download
// still keeps the running controller's values for a tag whose type is
// unchanged (deploy.ValuePlan). An online edit never writes it over an
// existing tag: the ladder and ST online partials (WriteRungs,
// WriteRoutine) carry no AOI Data at all, and an online edit refuses any
// tag change, so every instance it names exists on the controller already.
// The FBD routine import does carry it: Studio's routine-target import
// takes a context tag's Data only for a tag it creates, and keeps an
// existing tag's values (measured on Echo, 2026-12-02).
//
// The members go in the definition's order: Studio drops data whose
// members are out of order, with only a warning, and the tag starts at
// the definition's defaults (measured on Echo, 2026-12-02).
//
// A value the instance cannot carry refuses the write, naming the
// parameter; the writer never writes part of an instance.

// aoiMember is one member of an AOI instance's Decorated data.
type aoiMember struct {
	Name, DataType, Value string
}

// aoiData is an instance's data: EnableIn TRUE, EnableOut FALSE, then the
// block's Input and Output parameters in definition order, each from
// init (a parameter name to IEC literal text, ParseInit's form), else its
// declared initial value, else zero. An init entry naming no Input or
// Output parameter, or one that is not a literal of the parameter's type,
// is an error naming it.
func aoiData(a *aoiDef, init map[string]string) ([]aoiMember, error) {
	used := map[string]bool{}
	out := []aoiMember{{"EnableIn", "BOOL", "1"}, {"EnableOut", "BOOL", "0"}}
	for _, p := range a.Params {
		if p.Usage == "InOut" {
			continue
		}
		text, from := p.Init, "declared initial value"
		for k, v := range init {
			if strings.EqualFold(k, p.Name) {
				text, from = v, "initial value"
				used[k] = true
			}
		}
		if p.Struct != nil || p.Dim > 0 || scalarTypes[p.DataType] == "" {
			if text != "" {
				return nil, fmt.Errorf("%s parameter %s is a %s; an initializer sets only BOOL, integer, REAL and TIME parameters", a.Name, p.Name, p.DataType)
			}
			return nil, fmt.Errorf("%s parameter %s is an %s %s, which an Add-On Instruction instance cannot hold; make it VAR_IN_OUT", a.Name, p.Name, strings.ToLower(p.Usage), p.DataType)
		}
		val, ok := paramLiteral(p, text)
		if why := timeWhy(text); !ok && why != "" && strings.EqualFold(p.IEC, "TIME") {
			return nil, fmt.Errorf("%s parameter %s: %s: %s", a.Name, p.Name, from, why)
		}
		if !ok {
			return nil, fmt.Errorf("%s parameter %s: %s %q is not a %s literal", a.Name, p.Name, from, text, p.iecType())
		}
		out = append(out, aoiMember{p.Name, p.DataType, val})
	}
	var unknown []string
	for k := range init {
		if !used[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Slice(unknown, func(i, j int) bool { return strings.ToLower(unknown[i]) < strings.ToLower(unknown[j]) })
		k := unknown[0]
		if p := a.param(k); p != nil && p.Usage == "InOut" {
			return nil, fmt.Errorf("%s parameter %s is VAR_IN_OUT, a reference the call binds; it holds no value to initialize", a.Name, k)
		}
		return nil, fmt.Errorf("%s has no input or output %s (it has %s)", a.Name, k, a.valueParams())
	}
	return out, nil
}

// iecType is how the parameter is spelled in nautilus, for a message.
func (p *aoiParam) iecType() string {
	if p.IEC != "" {
		return p.IEC
	}
	return p.DataType
}

// paramLiteral spells an initial value of a parameter in Logix's
// Decorated form: "" is zero, a TIME parameter (a DINT of milliseconds)
// takes T#… text.
func paramLiteral(p aoiParam, text string) (string, bool) {
	text = strings.TrimSpace(text)
	if strings.EqualFold(p.IEC, "TIME") {
		if text == "" {
			return "0", true
		}
		ms, ok := parseTime(text) // a DINT of milliseconds, 0 to about 24.8 days
		if !ok {
			return "", false
		}
		return strconv.FormatInt(ms, 10), true
	}
	if text == "" {
		return zeroOf(p.DataType), true
	}
	switch p.DataType {
	case "REAL", "LREAL":
		// A REAL literal, or an integer one (1 → 1.0); finite and in the
		// type's range, never NaN or an infinity.
		f, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimPrefix(text, "REAL#"), "LREAL#"), 64)
		if err != nil {
			n, ok := parseInt(strings.TrimPrefix(strings.TrimPrefix(text, "REAL#"), "LREAL#"))
			if !ok {
				return "", false
			}
			f = float64(n)
		}
		lim := math.MaxFloat64
		if p.DataType == "REAL" {
			lim = math.MaxFloat32
		}
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > lim {
			return "", false
		}
		return formatReal(f), true
	}
	v, ok := literal(p.DataType, text)
	if !ok || v == "" {
		return "", false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if lim, has := intLimits[p.DataType]; has && (n < lim[0] || n > lim[1]) {
			return "", false
		}
	}
	return v, true
}

var intLimits = map[string][2]int64{
	"SINT": {math.MinInt8, math.MaxInt8},
	"INT":  {math.MinInt16, math.MaxInt16},
	"DINT": {math.MinInt32, math.MaxInt32},
}

// valueParams lists the parameters an initializer can set.
func (a *aoiDef) valueParams() string {
	var names []string
	for _, p := range a.Params {
		if p.Usage != "InOut" {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// writeAOIStructure writes an instance's data as the Decorated
// <Structure> a <Data> or <DefaultData> element holds.
func writeAOIStructure(w func(string, ...any), dataType string, ms []aoiMember) {
	w(`<Structure DataType="%s">`, attr(dataType))
	for _, m := range ms {
		if m.DataType == "BOOL" {
			w(`<DataValueMember Name="%s" DataType="BOOL" Value="%s"/>`, attr(m.Name), m.Value)
			continue
		}
		w(`<DataValueMember Name="%s" DataType="%s" Radix="%s" Value="%s"/>`, attr(m.Name), m.DataType, radixOf(m.DataType), m.Value)
	}
	w(`</Structure>`)
}

// ParseInit reads a structured initializer, `(Name := value, ...)`, the
// text after a declaration's := (IEC 61131-3 structured initialization),
// into its entries by name. A value is kept as written; a nested
// structure, a repeated name or a malformed entry is an error naming it.
// Every writer path reads an instance initializer through this.
func ParseInit(text string) (map[string]string, error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "(") || !strings.HasSuffix(text, ")") {
		return nil, fmt.Errorf("initial value %q is not a (Name := value, ...) list", text)
	}
	out := map[string]string{}
	seen := map[string]string{}
	inner := strings.TrimSpace(text[1 : len(text)-1])
	if inner == "" {
		return out, nil
	}
	parts := splitTop(inner)
	for i, item := range parts {
		if strings.TrimSpace(item) == "" && i == len(parts)-1 {
			continue // a trailing comma
		}
		k, v, ok := strings.Cut(item, ":=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !isIdent(k) || v == "" {
			return nil, fmt.Errorf("initializer entry %q is not Name := value", strings.TrimSpace(item))
		}
		if strings.HasPrefix(v, "(") {
			return nil, fmt.Errorf("%s: a nested structure value (%s) has no Logix form; an initializer sets the block's own inputs and outputs", k, v)
		}
		if prev, dup := seen[strings.ToLower(k)]; dup {
			return nil, fmt.Errorf("%s is given twice (%s and %s)", k, prev, v)
		}
		seen[strings.ToLower(k)] = v
		out[k] = v
	}
	return out, nil
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// manifestInit is a manifest init: for an instance tag ({PT: 5, Mode: 2})
// in ParseInit's form.
func manifestInit(v any) (map[string]string, error) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("init: %v is not a map of the block's inputs and outputs", v)
	}
	out := map[string]string{}
	seen := map[string]string{}
	for k, x := range m {
		if prev, dup := seen[strings.ToLower(k)]; dup {
			a, b := prev, k
			if b < a {
				a, b = b, a
			}
			return nil, fmt.Errorf("init: %s and %s name one member (names are not case-sensitive)", a, b)
		}
		seen[strings.ToLower(k)] = k
		switch y := x.(type) {
		case bool:
			out[k] = strings.ToUpper(strconv.FormatBool(y))
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			out[k] = fmt.Sprint(y)
		case float32:
			out[k] = strconv.FormatFloat(float64(y), 'g', -1, 32)
		case float64:
			out[k] = strconv.FormatFloat(y, 'g', -1, 64)
		case string:
			out[k] = y
		default:
			return nil, fmt.Errorf("init: %s: %v is not a value an instance member can take", k, x)
		}
	}
	return out, nil
}

// catalogAOI is the interface of a project block as an Add-On Instruction
// the controller already has, from the FBD writer's block catalog: only
// the parameters, which is all an instance's data needs. The FBD writer
// writes no AOI definition, so the block's body is not lowered.
func catalogAOI(t fbcatalog.Type) (*aoiDef, error) {
	a := &aoiDef{Name: t.Name}
	// Declaration order: Studio drops an instance's data whose members
	// are out of the definition's order (measured on Echo, 2026-12-02).
	// A catalog that lost it (every Order 0) is refused, never guessed.
	pins := append([]fbcatalog.Pin(nil), t.Pins...)
	known := len(pins) < 2
	for _, p := range pins {
		known = known || p.Order != 0
	}
	if !known {
		return nil, fmt.Errorf("the declaration order of %s's parameters is not known, so its data cannot be written in the definition's order", t.Name)
	}
	sort.SliceStable(pins, func(i, j int) bool { return pins[i].Order < pins[j].Order })
	for _, pin := range pins {
		p := aoiParam{Name: pin.Name, Init: pin.Init, IEC: strings.ToUpper(strings.TrimSpace(pin.Type))}
		switch pin.Dir {
		case "in":
			p.Usage = "Input"
		case "out":
			p.Usage = "Output"
		default:
			p.Usage = "InOut"
		}
		switch {
		case scalarTypes[p.IEC] != "":
			p.DataType = scalarTypes[p.IEC]
		case p.IEC == "TIME":
			p.DataType = "DINT"
		default:
			p.DataType = strings.TrimSpace(pin.Type)
			if arrayRe.MatchString(p.DataType) {
				p.Dim = 1 // an array: InOut only
			}
		}
		a.Params = append(a.Params, p)
	}
	return a, nil
}

// enableOutBlocks names, in upper case, the libraries' blocks whose ENO is
// the Add-On Instruction's own EnableOut ((* @logix enable-out *)): no
// parameter of it, as finishEnableOut has it for a ladder or ST caller.
func enableOutBlocks(libs []string) map[string]bool {
	out := map[string]bool{}
	for _, lib := range libs {
		if !strings.Contains(strings.ToLower(lib), "enable-out") {
			continue
		}
		code := strings.Split(strings.ReplaceAll(fbcatalog.StripComments(lib), "\r\n", "\n"), "\n")
		fs, _ := pragma.Scan(lib) // what is wrong with one, naut check says
		for _, f := range fs {
			if !f.EnableOut || !enoDeclRe.MatchString(code[f.Bind-1]) {
				continue // anywhere else it marks nothing (aoiParams)
			}
			for i := f.Bind - 1; i >= 0; i-- {
				if m := fbNameRe.FindStringSubmatch(code[i]); m != nil {
					out[strings.ToUpper(m[1])] = true
					break
				}
			}
		}
	}
	return out
}

// enoDeclRe is the one declaration enable-out marks.
var enoDeclRe = regexp.MustCompile(`(?i)^\s*ENO\s*:\s*BOOL\b`)

// paramDefault is a parameter's DefaultData value in the Decorated
// spelling: its declared initial value (aoiParams refused one that is not
// a literal of its type), else zero.
func paramDefault(p aoiParam) string {
	if v, ok := paramLiteral(p, p.Init); ok {
		return v
	}
	return zeroOf(p.DataType)
}

// l5kScalar is a Decorated scalar value in the L5K spelling.
func l5kScalar(dt, v string) string {
	if dt == "REAL" || dt == "LREAL" {
		f, _ := strconv.ParseFloat(v, 64)
		return l5kReal(f)
	}
	return v
}
