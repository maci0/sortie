package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"gopkg.in/yaml.v3"
)

type backendDefaults struct {
	Backend     string `yaml:"backend" json:"backend"`
	Host        string `yaml:"host" json:"host"`
	Provider    string `yaml:"provider" json:"provider"`
	NoHold      *bool  `yaml:"no_hold,omitempty" json:"no_hold,omitempty"`
	GPU         string `yaml:"gpu,omitempty" json:"gpu,omitempty"`
	GPUCount    int    `yaml:"gpu_count,omitempty" json:"gpu_count,omitempty"`
	RunPodCloud string `yaml:"runpod_cloud,omitempty" json:"runpod_cloud,omitempty"`
	RunPodImage string `yaml:"runpod_image,omitempty" json:"runpod_image,omitempty"`
}

type sortieConfig struct {
	CurrentContext string                     `yaml:"current_context" json:"current_context"`
	Defaults       backendDefaults            `yaml:"defaults" json:"defaults"`
	Contexts       map[string]backendDefaults `yaml:"contexts" json:"contexts"`
}

func (a *App) configCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "Compose manifest path for the preview")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	args, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	fileSet := fs.NFlag() > 0
	switch {
	case len(args) == 0 && fileSet:
		return a.compose(ctx, []string{"--file", *file, "config"})
	case len(args) == 0:
		return a.compose(ctx, []string{"config"})
	case (args[0] == "validate" || args[0] == "view") && fileSet:
		return usageErrf("--file only applies to config without validate or view")
	case (args[0] == "validate" || args[0] == "view") && len(args) != 1:
		return usageErrf("config %s takes no arguments", args[0])
	case args[0] != "validate" && args[0] != "view":
		return usageErrf("expected config validate, config view or config [--file PATH]%s", didYouMean(args[0], []string{"validate", "view"}))
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	cfg, data, err := loadSortieConfig(path)
	if err != nil {
		return err
	}
	if cfg.Contexts == nil {
		cfg.Contexts = map[string]backendDefaults{}
	}
	path = textbound.DisplayPath(path)
	if a.json {
		result := struct {
			Path   string        `json:"path"`
			Exists bool          `json:"exists"`
			Valid  bool          `json:"valid"`
			Config *sortieConfig `json:"config"`
		}{Path: path, Exists: data != nil, Valid: true}
		if args[0] == "view" {
			result.Config = &cfg
		}
		return a.emit(result)
	}
	if args[0] == "view" {
		enc := yaml.NewEncoder(a.Out)
		enc.SetIndent(2)
		return enc.Encode(cfg)
	}
	if data == nil {
		_, err = fmt.Fprintf(a.Out, "No configuration file at %s. Built-in defaults apply.\n", path)
	} else {
		_, err = fmt.Fprintf(a.Out, "Valid configuration at %s\n", path)
	}
	return err
}

func configPath() (string, error) {
	dir := strings.Trim(os.Getenv("XDG_CONFIG_HOME"), " \t\r\n")
	if dir == "" {
		home, err := textbound.HomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	if !filepath.IsAbs(dir) {
		return "", usageErrf("path in $XDG_CONFIG_HOME is relative")
	}
	return filepath.Join(dir, "sortie", "config.yaml"), nil
}

func loadSortieConfig(path string) (sortieConfig, []byte, error) {
	var cfg sortieConfig
	const maxConfigBytes = 1 << 20
	data, err := readRegularFileCapped(path, maxConfigBytes, false)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil, nil
	}
	if errors.Is(err, errFileTooLarge) {
		return cfg, nil, usageErrf("config.yaml exceeds 1 MiB")
	}
	if err != nil {
		return cfg, nil, fmt.Errorf("read config.yaml: %w", textbound.RedactFSErr(err))
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	decoded := &cfg
	err = d.Decode(&decoded)
	if err == io.EOF {
		return cfg, data, nil
	}
	if err == nil && decoded != nil {
		err = d.Decode(new(any)) // io.EOF unless a second document follows
	}
	if err != io.EOF {
		return cfg, nil, usageErrf("invalid config.yaml: expected one YAML mapping with known fields%s", yamlErrorLines(err))
	}
	if err := cfg.Defaults.normalize(); err != nil {
		return cfg, nil, err
	}
	for name, defaults := range cfg.Contexts {
		if !session.ValidName(name) {
			return cfg, nil, usageErrf("invalid context name in config.yaml")
		}
		if err := defaults.normalize(); err != nil {
			return cfg, nil, err
		}
		cfg.Contexts[name] = defaults
	}
	if _, found := cfg.Contexts[cfg.CurrentContext]; cfg.CurrentContext != "" && !found {
		return cfg, nil, usageErrf("current_context in config.yaml must name a defined context")
	}
	return cfg, data, nil
}

var yamlErrorLine = regexp.MustCompile(`^(?:yaml: )?line (\d+):`)

// yamlErrorLines returns the line numbers in a YAML decoder error as " (line 3)" or " (lines 3, 5)",
// at most five, or "" when it names none. The rest of the error quotes the file, so it is left out.
func yamlErrorLines(err error) string {
	if err == nil {
		return ""
	}
	msgs := []string{err.Error()}
	if typeErr, ok := errors.AsType[*yaml.TypeError](err); ok {
		msgs = typeErr.Errors
	}
	var lines []string
	for _, msg := range msgs {
		if m := yamlErrorLine.FindStringSubmatch(msg); m != nil && len(lines) < 5 && !slices.Contains(lines, m[1]) {
			lines = append(lines, m[1])
		}
	}
	switch len(lines) {
	case 0:
		return ""
	case 1:
		return " (line " + lines[0] + ")"
	default:
		return " (lines " + strings.Join(lines, ", ") + ")"
	}
}

// yamlDurationLines is yamlErrorLines for the values that are not durations.
func yamlDurationLines(err error) string {
	typeErr, ok := errors.AsType[*yaml.TypeError](err)
	if !ok {
		return ""
	}
	return yamlErrorLines(&yaml.TypeError{Errors: slices.DeleteFunc(slices.Clone(typeErr.Errors), func(msg string) bool {
		return !strings.HasSuffix(msg, notDuration)
	})})
}

func (d *backendDefaults) normalize() error {
	d.Backend = foldBackendName(textbound.TrimEnvToken(d.Backend))
	d.Host = textbound.TrimEnvToken(d.Host)
	d.Provider = foldBackendName(textbound.TrimEnvToken(d.Provider))
	d.GPU = textbound.TrimEnvToken(d.GPU)
	d.RunPodCloud = strings.ToLower(textbound.TrimEnvToken(d.RunPodCloud))
	d.RunPodImage = textbound.TrimEnvToken(d.RunPodImage)
	if d.Backend != "" && !session.KnownBackend(d.Backend) {
		return usageErrf("unknown backend in config.yaml")
	}
	if d.Host != "" {
		if _, err := backend.New("ssh", map[string]string{"host": d.Host}); err != nil {
			return usageErrf("invalid SSH host in config.yaml")
		}
	}
	if d.Provider != "" && !session.ValidProviderName(d.Provider) {
		return usageErrf("invalid provider name in config.yaml")
	}
	if d.GPU != "" && textbound.HasControl(d.GPU) {
		return usageErrf("invalid gpu in config.yaml")
	}
	if d.GPUCount < 0 || d.GPUCount > 8 {
		return usageErrf("gpu_count in config.yaml expects 1-8")
	}
	if d.RunPodCloud != "" && d.RunPodCloud != "secure" && d.RunPodCloud != "community" {
		return usageErrf("runpod_cloud in config.yaml expects secure or community")
	}
	if d.RunPodImage != "" && !session.ValidImage(d.RunPodImage) {
		return usageErrf("invalid runpod_image in config.yaml")
	}
	return nil
}

func (cfg sortieConfig) backendForContext(name string) backendDefaults {
	ctx := cfg.Contexts[name]
	noHold := cfg.Defaults.NoHold
	if ctx.NoHold != nil {
		noHold = ctx.NoHold
	}
	return backendDefaults{
		Backend:     cmp.Or(ctx.Backend, cfg.Defaults.Backend),
		Host:        cmp.Or(ctx.Host, cfg.Defaults.Host),
		Provider:    cmp.Or(ctx.Provider, cfg.Defaults.Provider),
		NoHold:      noHold,
		GPU:         cmp.Or(ctx.GPU, cfg.Defaults.GPU),
		GPUCount:    cmp.Or(ctx.GPUCount, cfg.Defaults.GPUCount),
		RunPodCloud: cmp.Or(ctx.RunPodCloud, cfg.Defaults.RunPodCloud),
		RunPodImage: cmp.Or(ctx.RunPodImage, cfg.Defaults.RunPodImage),
	}
}

func applyRunConfig(f *runFlags) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	cfg, _, err := loadSortieConfig(path)
	if err != nil {
		return err
	}
	defaults := cfg.backendForContext(cfg.CurrentContext)
	envBackend := foldBackendName(textbound.TrimEnvToken(os.Getenv("SORTIE_BACKEND")))
	f.backend = cmp.Or(f.backend, envBackend, defaults.Backend, defaultBackend)
	switch f.backend {
	case "ssh":
		f.host = cmp.Or(f.host, textbound.TrimEnvToken(os.Getenv("SORTIE_HOST")), defaults.Host)
	case "provider":
		envProvider := foldBackendName(textbound.TrimEnvToken(os.Getenv("SORTIE_PROVIDER")))
		f.provider = cmp.Or(f.provider, envProvider, defaults.Provider)
	case "grok":
		if !f.noHoldSet {
			if raw := textbound.TrimEnvToken(os.Getenv("SORTIE_NO_HOLD")); raw != "" {
				if strings.EqualFold(raw, "off") {
					f.noHold = false
				} else {
					v, perr := strconv.ParseBool(raw)
					if perr != nil {
						return usageErrf("SORTIE_NO_HOLD expects true or false (or 1/0)")
					}
					f.noHold = v
				}
			} else if defaults.NoHold != nil {
				f.noHold = *defaults.NoHold
			}
		}
	case "runpod":
		envGPU := textbound.TrimEnvToken(os.Getenv("SORTIE_RUNPOD_GPU"))
		if envGPU != "" && textbound.HasControl(envGPU) {
			return usageErrf("SORTIE_RUNPOD_GPU contains invalid characters")
		}
		f.gpu = cmp.Or(f.gpu, envGPU, defaults.GPU, "auto")
		if !f.gpuCountSet {
			if raw := textbound.TrimEnvToken(os.Getenv("SORTIE_RUNPOD_GPU_COUNT")); raw != "" {
				n, perr := strconv.Atoi(raw)
				if perr != nil || n < 1 || n > 8 {
					return usageErrf("SORTIE_RUNPOD_GPU_COUNT expects 1-8")
				}
				f.gpuCount = n
			} else if defaults.GPUCount > 0 {
				f.gpuCount = defaults.GPUCount
			} else {
				f.gpuCount = 1
			}
		}
		if f.runpodCloud == "" {
			if raw := strings.ToLower(textbound.TrimEnvToken(os.Getenv("SORTIE_RUNPOD_CLOUD"))); raw != "" {
				if raw != "secure" && raw != "community" {
					return usageErrf("SORTIE_RUNPOD_CLOUD expects secure or community")
				}
				f.runpodCloud = raw
			} else {
				f.runpodCloud = cmp.Or(defaults.RunPodCloud, "secure")
			}
		}
		if f.runpodImage == "" {
			if raw := textbound.TrimEnvToken(os.Getenv("SORTIE_RUNPOD_IMAGE")); raw != "" {
				if !session.ValidImage(raw) {
					return usageErrf("SORTIE_RUNPOD_IMAGE: not a container image reference")
				}
				f.runpodImage = raw
				f.runpodImageExplicit = true
			} else if defaults.RunPodImage != "" {
				f.runpodImage = defaults.RunPodImage
				f.runpodImageExplicit = true
			} else {
				f.runpodImage = backend.DefaultRunPodImage
			}
		}
	}
	return nil
}

func saveCurrentContext(path string, data []byte, name string) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return usageErrf("invalid config.yaml")
	}
	root := doc.Content[0] // A known context requires a mapping document.
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "current_context"}
	value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}
	found := false
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == key.Value {
			old := root.Content[i+1]
			old.Kind, old.Tag, old.Value = value.Kind, value.Tag, value.Value
			old.Alias, old.Content = nil, nil
			found = true
			break
		}
	}
	if !found {
		root.Content = append(root.Content, key, value)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("encode config.yaml: %w", err)
	}
	return textbound.RedactFSErr(textbound.WriteFileAtomic(path, buf.Bytes(), textbound.AtomicWriteOptions{
		Pattern: ".config-*.yaml",
		SyncDir: true,
	}))
}
