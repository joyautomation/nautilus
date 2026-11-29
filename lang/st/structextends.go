package st

import (
	"fmt"
	"strings"
)

// FlattenStruct lists a struct's members the way `lang/ir` does once it has
// flattened `STRUCT EXTENDS`: the base's members first (its own base's
// before them), then the struct's own. It works on the parsed declarations,
// for the tools that read the AST and never lower it (the Logix and Siemens
// writers, the LSP), so every one of them sees one flat member list.
//
// A base that is missing, is not a STRUCT, or closes a cycle is an error;
// the members found before it are still returned, so a tool can go on
// showing what it can while the compiler reports the refusal.
func FlattenStruct(decls []TypeDecl, td TypeDecl) ([]VarDecl, error) {
	return flattenStruct(decls, td, nil)
}

func flattenStruct(decls []TypeDecl, td TypeDecl, chain []string) ([]VarDecl, error) {
	body, ok := td.Type.(*StructType)
	if !ok {
		return nil, fmt.Errorf("TYPE %s is not a STRUCT", td.Name)
	}
	if body.Base == "" {
		return body.Fields, nil
	}
	for _, c := range chain {
		if strings.EqualFold(c, td.Name) {
			return body.Fields, fmt.Errorf("TYPE %s: STRUCT EXTENDS is a cycle: %s", td.Name, strings.Join(append(chain, td.Name), " -> "))
		}
	}
	for _, b := range decls {
		if !strings.EqualFold(b.Name, body.Base) {
			continue
		}
		if _, isStruct := b.Type.(*StructType); !isStruct {
			return body.Fields, fmt.Errorf("TYPE %s: STRUCT EXTENDS %s, which is not a STRUCT", td.Name, body.Base)
		}
		inherited, err := flattenStruct(decls, b, append(chain, td.Name))
		out := make([]VarDecl, 0, len(inherited)+len(body.Fields))
		out = append(out, inherited...)
		seen := map[string]bool{}
		for _, f := range inherited {
			seen[strings.ToLower(f.Name)] = true
		}
		for _, f := range body.Fields {
			if seen[strings.ToLower(f.Name)] {
				if err == nil {
					err = fmt.Errorf("TYPE %s: member %s repeats the one from %s", td.Name, f.Name, b.Name)
				}
				continue
			}
			out = append(out, f)
		}
		return out, err
	}
	return body.Fields, fmt.Errorf("TYPE %s: STRUCT EXTENDS %s, but no TYPE %s is declared", td.Name, body.Base, body.Base)
}
