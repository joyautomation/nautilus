package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// An Add-On Instruction with a local tag whose type is source-protected: the
// import has no declaration for the tag, so the block is here without it. A
// write that sends the block would take the tag off the controller; one that
// leaves the controller's block alone goes on.

const (
	sealedLocal = `<LocalTag Name="H" DataType="Hidden1" ExternalAccess="None">
<DefaultData Format="L5K">
<![CDATA[[1,0]]]>
</DefaultData>
</LocalTag>
`
	sealedSaid = "is here without its local tag(s) H : Hidden1"
)

// sealedDefs is the fixture with H in Scaler, which program Line calls, and
// without LevelWatch, which is built on Scaler.
func sealedDefs(t *testing.T) (proj, up string) {
	t.Helper()
	return defsVariant(t,
		element(t, readText(t, defsUpload), "LevelWatch")+"\n", "",
		`<AddOnInstructionDefinition Name="Scaler"`, hiddenAOI+"\n"+`<AddOnInstructionDefinition Name="Scaler"`,
		`<LocalTag Name="Gain"`, sealedLocal+`<LocalTag Name="Gain"`)
}

func postLogix(t *testing.T, base string, req map[string]any) string {
	t.Helper()
	body, _ := json.Marshal(req)
	res, err := http.Post(base+"/api/logix/deploy", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	said, _ := io.ReadAll(res.Body)
	return string(said)
}

// The write and the deploy of the whole project are refused, before the agent
// is asked anything; the diff still judges all of it.
func TestLogixBlockWithoutItsSealedLocalIsNotSent(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	proj, up := sealedDefs(t)
	lib := filepath.Join(proj, "lib", "Scaler.ld")
	if src := readText(t, lib); !strings.Contains(src, `not-carried: "H : Hidden1"`) {
		t.Fatalf("the import does not say what Scaler is without:\n%s", src)
	}
	doc, said, code := writeLine(t, proj)
	if code == 0 || doc != "" || !strings.Contains(said, "Scaler "+sealedSaid) || !strings.Contains(said, "naut logix write --onto") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
	// A build, the plan of a download, the download itself and an online edit.
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    comm-path: "+flagPath+"\n    writes: allowed\n    downloads: allowed\n")
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "\naudit:\n  path: " + filepath.Join(proj, "journal") + "\n" })
	f.controllerL5X = readText(t, up)
	for _, args := range [][]string{{}, {"--download"}, {"--download", "--yes", "--program-mode", "--confirm", "Mini", "--plan", "0123456789abcdef"}, {"--online"}} {
		out := ""
		said, _ := captureStderr(t, func() int {
			out = captureStdout(t, func() int {
				code = runLogixDeploy(append(append([]string{"--agent", url}, args...), proj))
				return code
			})
			return code
		})
		if out += said; code == 0 || !strings.Contains(out, "Scaler "+sealedSaid) || strings.Contains(out, "download is needed") || len(f.seen) != 0 {
			t.Errorf("%v: exit %d, the agent was asked %v:\n%s", args, code, f.seen, out)
		}
	}
	out, _ := diffAll(t, proj, up)
	if !regexp.MustCompile(`CHANGED\s+tag AOI:Scaler\.H\n`).MatchString(out) || !regexp.MustCompile(`SAME\s+routine Line/Main\n`).MatchString(out) || strings.Contains(out, sealedSaid) {
		t.Errorf("the diff:\n%s", out)
	}
	// A project imported before says nothing of it, and is written as it was.
	editFile(t, lib, func(s string) string { return strings.Replace(s, `, not-carried: "H : Hidden1"`, "", 1) })
	if doc, said, code := writeLine(t, proj); code != 0 || strings.Contains(element(t, doc, "Scaler"), "Hidden1") {
		t.Errorf("without the key: exit %d:\n%s", code, said)
	}
}

// Served, the plan, the download and the online edit are refused with the same
// words, and nothing is sent. The online edit could not go before either: the
// project's Scaler lacks H, which read as a change that needs a download.
func TestLogixServeBlockWithoutItsSealedLocal(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("NAUTILUS_TOKEN", "")
	host, port, _ := emulateSpec(t, moduleIOController())
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	proj, up := sealedDefs(t)
	f.controllerL5X = readText(t, up)
	editOnce(t, filepath.Join(proj, "nautilus.yaml"), "    controller: Mini\n", "    controller: Mini\n    agent: "+agent+"\n    comm-path: AB_ETH-1\\10.0.0.5\\Backplane\\0\n    downloads: allowed\n    writes: allowed\n")
	src := strings.Replace(readText(t, filepath.Join(proj, "Line.ld")), "GT(s1.Out, 10.0)", "GT(s1.Out, 11.0)", 1)
	base := serveLogix(t, "--host", host, "--port", port, "--poll", "30ms", "--project", proj)
	for _, req := range []map[string]any{
		{"mode": "online", "source": src},
		{"mode": "plan", "source": src},
		{"mode": "download", "source": src, "confirm": "Mini", "plan": "0123456789abcdef", "programMode": true},
	} {
		f.seen = nil
		if said := postLogix(t, base, req); !strings.Contains(said, sealedSaid) || strings.Contains(said, "download is needed") {
			t.Errorf("%s is not refused for H:\n%s", req["mode"], said)
		}
		for _, call := range f.seen {
			if strings.HasSuffix(call, "/download") || strings.HasPrefix(call, "PUT ") || f.importRungs != nil {
				t.Errorf("%s: the agent was sent something: %v", req["mode"], f.seen)
				break
			}
		}
	}
}

// The import names each such local, and each other that it could not declare
// and left out (a MESSAGE no rung names), the block being without it as well.
// A block whose logic names H is incomplete besides, and refused for that
// first, as it was.
func TestLogixImportNamesTheSealedLocals(t *testing.T) {
	block := `<AddOnInstructionDefinition Name="Scaler"`
	tag := func(name, typ, more string) string {
		return strings.NewReplacer(`Name="H"`, `Name="`+name+`"`, `DataType="Hidden1"`, `DataType="`+typ+`"`+more).Replace(sealedLocal)
	}
	proj, _ := defsVariant(t, block, hiddenAOI+"\n"+block,
		`<LocalTag Name="Gain"`, tag("H", "HIDDEN1", "")+tag("M", "MESSAGE", "")+tag("K", "Hidden1", ` Dimensions="4"`)+`<LocalTag Name="Gain"`)
	if src := readText(t, filepath.Join(proj, "lib", "Scaler.ld")); !strings.Contains(src, `, not-carried: "H : HIDDEN1, M : MESSAGE, K : Hidden1[4]", description:`) {
		t.Errorf("want H, M and K:\n%s", src)
	}
	for _, f := range []string{"BatchTotal.ld", "LevelWatch.ld"} {
		if src := readText(t, filepath.Join(proj, "lib", f)); strings.Contains(src, "not-carried") {
			t.Errorf("%s has every local:\n%s", f, src)
		}
	}
	// A block with an ST body says it too.
	ld := readText(t, defsUpload)
	ld = ld[strings.Index(ld, `<AddOnInstructionDefinition Name="Scaler"`):]
	ld = ld[strings.Index(ld, "<Routine "):strings.Index(ld, "</Routines>")]
	proj, _ = defsVariant(t, ld, "<Routine Name=\"Logic\" Type=\"ST\">\n<STContent>\n<Line Number=\"0\">\n<![CDATA[Out := Raw * Gain;]]>\n</Line>\n</STContent>\n</Routine>\n",
		block, hiddenAOI+"\n"+block, `<LocalTag Name="Gain"`, sealedLocal+`<LocalTag Name="Gain"`)
	dropSource(t, proj, "LevelWatch") // built on Scaler, and refused for that
	if _, said, code := writeLine(t, proj); code == 0 || !strings.Contains(said, "Scaler "+sealedSaid) || strings.Contains(readText(t, filepath.Join(proj, "lib", "Scaler.st")), "LD\n") {
		t.Errorf("an ST block: exit %d:\n%s", code, said)
	}
	proj, _ = defsVariant(t, block, hiddenAOI+"\n"+block, `<LocalTag Name="Gain"`, sealedLocal+`<LocalTag Name="Gain"`,
		"<![CDATA[MUL(Raw,Gain,Out);]]>", "<![CDATA[Hidden1(H,Raw);]]>")
	if _, said, code := writeLine(t, proj); code == 0 || strings.Contains(said, sealedSaid) || !strings.Contains(said, "Scaler") {
		t.Errorf("a rung names H: exit %d:\n%s", code, said)
	}
}

// A recorded project sends routines only. The one that calls the block goes,
// by --onto, online and by download, and the controller's block stays as it
// is, also when the block was edited here: that edit is never sent.
func TestLogixSealedLocalStaysWhereRoutinesAreSent(t *testing.T) {
	up := splitAOIUpload(t)
	editFile(t, up, func(s string) string {
		s = strings.Replace(s, `<AddOnInstructionDefinition Name="Pulse"`, hiddenAOI+"\n"+`<AddOnInstructionDefinition Name="Pulse"`, 1)
		return strings.Replace(s, "<LocalTags/>", "<LocalTags>\n"+sealedLocal+"</LocalTags>", 1)
	})
	pulse := element(t, readText(t, up), "Pulse")
	if !strings.Contains(pulse, `DataType="Hidden1"`) {
		t.Fatal("Pulse has no H, so this shows nothing")
	}
	manual := func(proj string) {
		editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string {
			out := strings.Replace(s, "( Lamp )", "( Flag )", 1)
			if out == s {
				t.Fatalf("Manual has no Lamp:\n%s", s)
			}
			return out
		})
	}
	block := func(proj string) {
		editFile(t, filepath.Join(proj, "lib", "Pulse.ld"), func(s string) string {
			out := strings.Replace(s, "Go ( Q )", "/Go ( Q )", 1)
			if out == s {
				t.Fatalf("Pulse has no such rung:\n%s", s)
			}
			return out
		})
	}
	// want is what the controller holds after a path that sent routine Manual,
	// or the upload as it was.
	check := func(t *testing.T, how, doc string, sent bool) {
		t.Helper()
		if element(t, doc, "Pulse") != pulse || !strings.Contains(doc, hiddenAOI) {
			t.Errorf("%s: the controller's Pulse or Hidden1 changed:\n%s", how, element(t, doc, "Pulse"))
		}
		if _, el := routineEl(t, []byte(doc), "Manual"); strings.Contains(el, "OTE(Flag)") != sent {
			t.Errorf("%s: want Manual sent: %v\n%s", how, sent, el)
		}
	}
	noBlock := func(t *testing.T, partials []string) {
		t.Helper()
		for _, pt := range partials {
			if strings.Contains(pt, "<AddOnInstructionDefinition ") {
				t.Errorf("a partial carries a block:\n%s", pt)
			}
		}
	}
	for _, edited := range []bool{false, true} {
		name := "the caller edited"
		if edited {
			name = "the block edited too"
		}
		project := func(t *testing.T) string {
			proj := downloadProject(t, up)
			manual(proj)
			if edited {
				block(proj)
			}
			return proj
		}
		const refused = "refused: routine AOI:Pulse/Logic: "
		t.Run(name, func(t *testing.T) {
			doc, said, code := ontoRun(t, project(t), up)
			if edited {
				if code != 1 || len(doc) != 0 || !strings.Contains(said, refused) {
					t.Errorf("--onto: exit %d:\n%s", code, said)
				}
			} else if code != 0 {
				t.Errorf("--onto: exit %d:\n%s", code, said)
			} else {
				check(t, "--onto", string(doc), true)
			}

			f := newLineController(t, up)
			out, said, code := f.edit(project(t))
			if (code == 0) == edited || len(f.imports) != map[bool]int{true: 0, false: 1}[edited] || edited && !strings.Contains(out, refused) {
				t.Errorf("online: exit %d, %d import(s):\n%s%s", code, len(f.imports), out, said)
			}
			check(t, "online", f.running, !edited)
			noBlock(t, f.imports)

			// The same edit from the editor: the plan first, then that plan.
			served := project(t)
			f = newLineController(t, up)
			captureStdout(t, func() int {
				plan, said := linePlane(t, f, served)
				ep, err := plan("Line/Manual")
				if edited {
					if err == nil && ep.Refused == "" || len(f.imports) != 0 {
						t.Errorf("served: %+v, %v, %d import(s)", ep, err, len(f.imports))
					}
					return 0
				}
				if err != nil || ep.Refused != "" {
					t.Errorf("served: %+v, %v", ep, err)
					return 0
				}
				if rep, err := sendPlan(ep, said); err != nil || !rep.Verified || len(f.imports) != 1 {
					t.Errorf("served: %+v, %v, %d import(s)", rep, err, len(f.imports))
				}
				return 0
			})
			check(t, "served", f.running, !edited)
			noBlock(t, f.imports)

			d, proj := newLineDownloader(t, up), project(t)
			if edited {
				out, said, code := d.deploy(proj, "--download")
				if code == 0 || len(d.partials) != 0 || planTokenRe.MatchString(said) || !strings.Contains(out, refused) {
					t.Errorf("download: exit %d, %d import(s):\n%s%s", code, len(d.partials), out, said)
				}
				return
			}
			name, token, _ := d.plan(proj)
			if out, said, code := d.confirm(proj, name, token); code != 0 || d.downloads != 1 {
				t.Errorf("download: exit %d:\n%s%s", code, out, said)
			}
			check(t, "download", d.running, true)
			noBlock(t, d.partials)
		})
	}
}

// Only the renders of the diff, which the plans of single routines go by too,
// say that they are never sent whole: no write and no deploy does.
func TestLogixNeverSentWholeIsSaidByTheDiffAlone(t *testing.T) {
	var at []string
	err := filepath.WalkDir(filepath.Join("..", ".."), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "website" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for range regexp.MustCompile(`NeverSentWhole(:| =)`).FindAllString(string(raw), -1) {
			at = append(at, filepath.ToSlash(strings.TrimPrefix(p, filepath.Join("..", "..")+string(filepath.Separator))))
		}
		return nil
	})
	sort.Strings(at)
	if want := "cmd/naut/logixdiff.go"; err != nil || strings.Join(at, " ") != want {
		t.Errorf("%v: said in %v, want %s", err, at, want)
	}
}

// A local the import leaves out is named in the block's note also when its
// nautilus name is another local's (Exit beside Exit_), so the block is not
// sent short with only a line in the notes.
func TestLogixImportNamesALocalWhoseNameClashes(t *testing.T) {
	block := `<AddOnInstructionDefinition Name="Scaler"`
	tag := func(name string) string {
		return strings.NewReplacer(`Name="H"`, `Name="`+name+`"`, `DataType="Hidden1"`, `DataType="DINT"`).Replace(sealedLocal)
	}
	proj, _ := defsVariant(t, block, block, `<LocalTag Name="Gain"`, tag("Exit")+tag("Exit_")+`<LocalTag Name="Gain"`)
	src := readText(t, filepath.Join(proj, "lib", "Scaler.ld"))
	if !strings.Contains(src, `not-carried: "Exit`) {
		t.Errorf("want the clashing local named:\n%s", src)
	}
}
