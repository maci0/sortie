package cli

import (
	"bytes"
	"context"
	"flag"
	"reflect"
	"text/template"

	"github.com/maci0/sortie/internal/session"
)

type statusOutput struct {
	Name         *string    `json:"name"`
	Labels       []string   `json:"labels"`
	ID           string     `json:"id"`
	Backend      string     `json:"backend"`
	Repo         *string    `json:"repo"`
	Branch       *string    `json:"branch"`
	Profile      string     `json:"profile"`
	Machine      string     `json:"machine"`
	MachineError *string    `json:"machine_error"`
	Run          string     `json:"run"`
	Resumed      bool       `json:"resumed"`
	GPU          *string    `json:"gpu"`
	GPUCount     *int       `json:"gpu_count"`
	CostPerHour  *float64   `json:"cost_per_hour"`
	Inventory    *inventory `json:"inventory,omitempty"`
}

func (a *App) inspect(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	format := fs.String("format", "", "render a Go text template")
	fs.StringVar(format, "f", "", "short for --format")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	var tmpl *template.Template
	if fs.NFlag() != 0 {
		if a.json {
			return usageErrf("inspect --format cannot be combined with JSON output")
		}
		if notTemplate(*format) {
			if *format == "json" {
				return usageErrf("--format takes a Go template; for JSON use sortie -o json inspect")
			}
			return usageErrf("--format takes a Go template")
		}
		var err error
		tmpl, err = template.New("inspect").Option("missingkey=error").Parse(*format)
		if err != nil {
			return usageErrf("inspect --format: %v", err)
		}
	}
	return a.withTarget(ctx, ids, func(s *session.Session) error {
		if tmpl == nil {
			return a.status(ctx, s, false)
		}
		result, err := a.readStatus(ctx, s, false)
		if err != nil {
			return err
		}
		var rendered bytes.Buffer
		if err := tmpl.Execute(&rendered, templateData(reflect.ValueOf(result))); err != nil {
			return usageErrf("inspect --format: %v", err)
		}
		if rendered.Len() > 0 && rendered.Bytes()[rendered.Len()-1] != '\n' {
			rendered.WriteByte('\n')
		}
		_, err = rendered.WriteTo(a.Out)
		return err
	})
}
