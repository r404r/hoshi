package theme

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func writeTheme(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestExternalThemeRoles(t *testing.T) {
	var pal Theme
	bindings := roles(&pal)
	fields := reflect.TypeOf(pal)
	for i := 1; i < fields.NumField(); i++ {
		name := fields.Field(i).Name
		r, ok := bindings[name]
		if !ok || r.group == "" || r.target != reflect.ValueOf(&pal).Elem().Field(i).Addr().Interface().(*string) {
			t.Errorf("incorrect or missing binding for %s", name)
		}
	}
}

func TestExternalThemeInheritanceAndLinks(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { LoadDir(t.TempDir()) })
	writeTheme(t, dir, "child", `{"name":"child","extends":"parent","overrides":{"Prompt":{"bold":true,"fg":"#1020FF"}}}`)
	writeTheme(t, dir, "parent", `{"name":"parent","extends":"blue","highlights":{
 "Normal":{"fg":"#020304","bg":"NONE"},
 "Function":{"link":"custom"},"custom":{"link":"Title"},"Title":{"fg":"#aabbcc"},
 "Visual":{"bg":"#DEAD00","reverse":true},"DiffAdd":{"fg":"#fedcba","bg":"#000000"}
 }}`)
	if err := LoadDir(dir); err != nil {
		t.Fatal(err)
	}
	if names := Names(); !slices.Equal(names, []string{"default", "blue", "child", "kanagawa", "parent"}) {
		t.Fatal(names)
	}
	got, ok := Lookup(" CHILD ")
	if !ok || got.Background != "" || got.Foreground != "38;2;2;3;4" || got.Tool != "38;2;170;187;204" || got.Prompt != "1;38;2;16;32;255" || got.FooterFG != Blue().FooterFG || got.VisualFG != "38;2;222;173;0" || got.VisualBG != "48;2;2;3;4" || got.DiffAdded != "38;2;254;220;186;48;2;0;0;0" {
		t.Fatalf("%+v", got)
	}
	if parent, _ := Lookup("parent"); parent.Prompt != parent.Tool {
		t.Fatal("child mutated parent")
	}
}

func TestBrokenExternalThemesAreIsolated(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { LoadDir(t.TempDir()) })
	for name, data := range map[string]string{
		"blue": `{"name":"blue"}`, "broken": `{`, "trailing": `{"name":"trailing"} {}`,
		"large": strings.Repeat(" ", maxThemeSize+1),
		"wrong": `{"name":"other"}`, "bad name": `{"name":"bad name"}`,
		"a": `{"name":"a","extends":"b"}`, "b": `{"name":"b","extends":"a"}`,
		"missing": `{"name":"missing","extends":"absent"}`,
		"link":    `{"name":"link","highlights":{"Function":{"link":"Function"}}}`,
		"escape":  `{"name":"escape","highlights":{"Normal":{"fg":"\u001b[0m"}}}`,
		"role":    `{"name":"role","overrides":{"Name":{"fg":"#FFFFFF"}}}`,
		"typo":    `{"name":"typo","highlights":{"Cursor":{"fgg":"#abcdef"}}}`,
		"good":    `{"name":"good","extends":"kanagawa"}`,
	} {
		writeTheme(t, dir, name, data)
	}
	if err := LoadDir(dir); err == nil {
		t.Fatal("expected invalid file diagnostics")
	}
	if names := Names(); !slices.Equal(names, []string{"default", "blue", "good", "kanagawa"}) {
		t.Fatal(names)
	}
	if b, _ := Lookup("blue"); b != Blue() {
		t.Fatal("builtin overwritten")
	}
}
