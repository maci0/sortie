package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"text/template"
)

func TestInspectFormat(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Profile = "shell"
	s.Name = "worker"
	s.Labels = []string{"role=demo"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"inspect", "--format", "{{.ID}} {{.Name}} {{.Run}} {{index .Labels 0}} {{.Inventory.OS}}", s.Name}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, s.ID+" worker disabled role=demo ") || strings.Count(got, "\n") != 1 || strings.Contains(got, "<nil>") {
		t.Fatalf("inspect format = %q", got)
	}
	out.Reset()
	var usage usageError
	if err := a.dispatch(t.Context(), []string{"inspect", "--format=prefix {{.Nonexistent}}", s.ID}); !errors.As(err, &usage) || out.Len() != 0 {
		t.Fatalf("failed template wrote %q, returned %v", out, err)
	}
}

// A template sees an absent field as empty. A nil pointer printed as <nil> and eq refused every pointer.
func TestInspectFormatAbsentFields(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Profile = "shell"
	s.Repo, s.Branch = "", ""
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ format, want string }{
		{"[{{.Name}}][{{.Repo}}][{{.Branch}}][{{.MachineError}}]", "[][][][]\n"},
		{`{{if eq .Name "worker"}}yes{{else}}no{{end}}{{if .Repo}} repo{{end}}`, "no\n"},
		{"{{.Name}}", ""},
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{"inspect", "--format", tt.format, s.ID}); err != nil || out.String() != tt.want {
			t.Errorf("%s wrote %q, %v; want %q", tt.format, out, err, tt.want)
		}
	}
	// The inventory of a machine that did not answer.
	out.Reset()
	const cpus = "[{{.Inventory.LogicalCPUs}}]{{with .Inventory.LogicalCPUs}}{{.}}{{else}}unknown{{end}}"
	data := templateData(reflect.ValueOf(statusOutput{Inventory: &inventory{}}))
	if err := template.Must(template.New("").Parse(cpus)).Execute(out, data); err != nil || out.String() != "[]unknown" {
		t.Errorf("%s wrote %q, %v", cpus, out, err)
	}
}

func TestInspectFormatUsage(t *testing.T) {
	a, _, out := streamCmdFixture(t)
	for _, args := range [][]string{
		{"inspect", "--format={{", "0101-000000"},
		{"-o", "json", "inspect", "--format={{.ID}}", "0101-000000"},
	} {
		var usage usageError
		if err := a.dispatch(t.Context(), args); !errors.As(err, &usage) || out.Len() != 0 {
			t.Fatalf("%v wrote %q, returned %v", args, out, err)
		}
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"help", "inspect"}); err != nil || !strings.Contains(out.String(), "--format") {
		t.Fatalf("help inspect = %q, %v", out, err)
	}
	sc := schemaFor(t, "inspect")
	if len(sc.Args) != 2 || sc.Args[1].Name != "--format" {
		t.Fatalf("inspect schema args = %+v", sc.Args)
	}
}

func TestInspectUsesSingleConnection(t *testing.T) {
	for _, profile := range []string{"shell", "bench"} {
		t.Run(profile, func(t *testing.T) {
			f := newFixture(t)
			f.s.Profile = profile
			f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
			if err := f.app.Store.Save(f.s); err != nil {
				t.Fatal(err)
			}
			before := f.srv.Conns()
			if _, err := f.app.readStatus(t.Context(), f.s, false); err != nil {
				t.Fatal(err)
			}
			if got := f.srv.Conns() - before; got != 1 {
				t.Errorf("inspect (%s) made %d SSH connections, want 1", profile, got)
			}
		})
	}
}
