package cli

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/maci0/sortie/internal/session"
)

func init() {
	addCommand((*App).contextCommand, "context ls | context show [NAME] | context use NAME",
		"List, show or select a backend context from config.yaml.", "context use lab", "idempotent",
		[]schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"ls", "show", "use"}, Description: "list, show or select a backend context"},
			{Name: "NAME", Type: "string", Description: "required for use, optional for show"},
		}, str("current_context"), stringsField("contexts"), str("name"), str("backend"), str("host"), str("provider"),
		schemaField{Name: "no_hold", Type: "boolean", Nullable: true},
		str("gpu"), integer("gpu_count"), str("runpod_cloud"), str("runpod_image"))
}

type contextOutput struct {
	CurrentContext string   `json:"current_context"`
	Contexts       []string `json:"contexts"`
	Name           string   `json:"name"`
	Backend        string   `json:"backend"`
	Host           string   `json:"host"`
	Provider       string   `json:"provider"`
	NoHold         *bool    `json:"no_hold"`
	GPU            string   `json:"gpu"`
	GPUCount       int      `json:"gpu_count"`
	RunPodCloud    string   `json:"runpod_cloud"`
	RunPodImage    string   `json:"runpod_image"`
}

func (a *App) contextCommand(_ context.Context, args []string) error {
	action := first(args)
	var name string
	switch action {
	case "ls":
		if len(args) != 1 {
			return usageErrf("context ls takes no arguments")
		}
	case "show":
		if len(args) > 2 {
			return usageErrf("context show takes at most one context NAME")
		}
		if len(args) == 2 {
			name = args[1]
			if !session.ValidName(name) {
				return usageErrf("invalid context name (%s)", nameRules)
			}
		}
	case "use":
		if len(args) != 2 {
			return usageErrf("context use requires a context NAME")
		}
		name = args[1]
		if !session.ValidName(name) {
			return usageErrf("invalid context name (%s)", nameRules)
		}
	default:
		return usageErrf("expected context ls, show [NAME] or use NAME%s", didYouMean(action, []string{"ls", "show", "use"}))
	}

	path, err := configPath()
	if err != nil {
		return err
	}
	cfg, data, err := loadSortieConfig(path)
	if err != nil {
		return err
	}
	if name != "" {
		if _, found := cfg.Contexts[name]; !found {
			return withKind(kindNotFound, fmt.Errorf("unknown context %q", name))
		}
	}
	if action == "use" && cfg.CurrentContext != name {
		if err := saveCurrentContext(path, data, name); err != nil {
			return err
		}
		cfg.CurrentContext = name
	}
	if name == "" {
		name = cfg.CurrentContext
	}
	defs := cfg.backendForContext(name)
	out := contextOutput{
		CurrentContext: cfg.CurrentContext,
		Contexts:       slices.Sorted(maps.Keys(cfg.Contexts)),
		Name:           name,
		Backend:        cmp.Or(defs.Backend, defaultBackend),
		Host:           defs.Host,
		Provider:       defs.Provider,
		NoHold:         defs.NoHold,
		GPU:            defs.GPU,
		GPUCount:       defs.GPUCount,
		RunPodCloud:    defs.RunPodCloud,
		RunPodImage:    defs.RunPodImage,
	}
	if out.Contexts == nil {
		out.Contexts = []string{}
	}
	if out.Backend != "ssh" {
		out.Host = ""
	}
	if out.Backend != "provider" {
		out.Provider = ""
	}
	if out.Backend != "grok" {
		out.NoHold = nil
	}
	if out.Backend != "runpod" {
		out.GPU = ""
		out.GPUCount = 0
		out.RunPodCloud = ""
		out.RunPodImage = ""
	}
	if a.json {
		return a.emit(out)
	}
	switch action {
	case "ls":
		if len(out.Contexts) == 0 {
			a.note("no contexts in config.yaml")
		}
		for _, name := range out.Contexts {
			mark := " "
			if name == cfg.CurrentContext {
				mark = "*"
			}
			if _, err = fmt.Fprintf(a.Out, "%s %s\n", mark, name); err != nil {
				return err
			}
		}
	case "show":
		_, err = fmt.Fprintf(a.Out, "Context: %s\nBackend: %s\n", cmp.Or(out.Name, "(defaults)"), out.Backend)
		if err == nil && out.Host != "" {
			_, err = fmt.Fprintf(a.Out, "Host: %s\n", out.Host)
		}
		if err == nil && out.Provider != "" {
			_, err = fmt.Fprintf(a.Out, "Provider: %s\n", out.Provider)
		}
		if err == nil && out.NoHold != nil {
			_, err = fmt.Fprintf(a.Out, "No-hold: %t\n", *out.NoHold)
		}
		if err == nil && out.GPU != "" {
			_, err = fmt.Fprintf(a.Out, "GPU: %s\n", out.GPU)
		}
		if err == nil && out.GPUCount > 0 {
			_, err = fmt.Fprintf(a.Out, "GPU count: %d\n", out.GPUCount)
		}
		if err == nil && out.RunPodCloud != "" {
			_, err = fmt.Fprintf(a.Out, "RunPod cloud: %s\n", out.RunPodCloud)
		}
		if err == nil && out.RunPodImage != "" {
			_, err = fmt.Fprintf(a.Out, "RunPod image: %s\n", out.RunPodImage)
		}
	case "use":
		_, err = fmt.Fprintln(a.Out, name)
	}
	return err
}
