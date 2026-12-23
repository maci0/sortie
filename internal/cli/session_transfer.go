package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const sessionExportVersion = 1
const maxSessionExportBytes = 16 << 10

func init() {
	addCommand((*App).sessionTransfer, "session export ID | session import FILE | session recover FILE",
		"Export session metadata as JSON, import an SSH export, or restore a trusted private session record.",
		"session export worker", "non_idempotent", []schemaArg{
			{Name: "ACTION", Type: "string", Required: true, Enum: []string{"export", "import", "recover"}, Description: "export metadata, import an SSH export, or recover a private record"},
			{Name: "ID_OR_FILE", Type: "string", Required: true, Description: "session ID or name to export, or file to import or recover"},
		}, str("action"), str("id"), schemaField{Name: "record", Type: "object", Nullable: true, Fields: []schemaField{
			integer("version"), str("id"), str("name"), str("backend"), str("profile"), str("created"), str("ssh_host"),
			str("repo"), str("branch"), str("base"), str("workdir"), str("image"), boolean("importable"),
		}})
}

type sessionTransferResult struct {
	Action string         `json:"action"`
	ID     string         `json:"id"`
	Record *sessionExport `json:"record"`
}

type sessionExport struct {
	Version    int       `json:"version"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Backend    string    `json:"backend"`
	Profile    string    `json:"profile"`
	Created    time.Time `json:"created"`
	SSHHost    string    `json:"ssh_host"`
	Repo       string    `json:"repo"`
	Branch     string    `json:"branch"`
	Base       string    `json:"base"`
	Workdir    string    `json:"workdir"`
	Image      string    `json:"image"`
	Importable bool      `json:"importable"`
}

func (a *App) sessionTransfer(ctx context.Context, args []string) error {
	action := first(args)
	switch action {
	case "export", "import", "recover":
		if len(args) != 2 {
			return usageErrf("expected session export ID, import FILE or recover FILE")
		}
		if args[1] == "" {
			if action == "export" {
				return errEmptyID
			}
			return usageErrf("expected session export ID, import FILE or recover FILE")
		}
	default:
		return a.badAction("session", "export ID, import FILE or recover FILE", args)
	}
	operand := args[1]
	var s *session.Session
	var err error
	switch action {
	case "export":
		s, err = a.resolve(ctx, operand)
		if err != nil {
			return err
		}
		record := exportSession(s)
		return a.emit(sessionTransferResult{action, s.ID, &record})
	case "import":
		s, err = importSession(ctx, operand)
	case "recover":
		dir, name := filepath.Split(filepath.Clean(operand))
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || !session.ValidID(id) {
			return usageErrf("recovery requires a private ID.json session record")
		}
		s, err = (session.Store{Dir: dir}).Load(id)
		if err != nil {
			if errors.As(err, new(session.NotFoundError)) {
				return fmt.Errorf("open session record: %w", textbound.RedactFSErr(os.ErrNotExist))
			}
			return errors.New("cannot recover private session record: check its format, ownership and permissions")
		}
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.Store.SaveNew(s); err != nil {
		return err
	}
	if a.json {
		return a.emit(sessionTransferResult{action, s.ID, nil})
	}
	_, err = fmt.Fprintln(a.Out, s.ID)
	return err
}

func exportSession(s *session.Session) sessionExport {
	record := sessionExport{
		Version: sessionExportVersion, ID: s.ID, Name: s.Name, Backend: s.Backend, Profile: cmp.Or(s.Profile, remote.ProfileGauntlet),
		Created: s.Created, Repo: s.Repo, Branch: s.Branch, Base: s.Base, Workdir: s.Workdir, Image: s.Image,
	}
	if s.Backend == "ssh" && s.Transport == session.TransportSSH && s.Addr != "" {
		record.SSHHost = s.Addr
		if s.User != "" {
			record.SSHHost = s.User + "@" + s.Addr
		}
		record.Importable = s.NomadIP == "" && s.DeployKeyID == 0
	}
	return record
}

func importSession(ctx context.Context, path string) (*session.Session, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return nil, fmt.Errorf("open session export: %w", textbound.RedactFSErr(err))
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSessionExportBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read session export: %w", textbound.RedactFSErr(err))
	}
	if len(data) > maxSessionExportBytes || !utf8.Valid(data) {
		return nil, errors.New("session export exceeds 16 KiB or contains invalid UTF-8")
	}
	var input sessionTransferResult
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var extra json.RawMessage
	if dec.Decode(&input) != nil || !errors.Is(dec.Decode(&extra), io.EOF) || !uniqueExportKeys(data, true) {
		return nil, errors.New("invalid session export JSON")
	}
	record := input.Record
	if input.Action != "export" || record == nil || input.ID != record.ID || record.Version != sessionExportVersion {
		return nil, errors.New("invalid session export action, ID or version")
	}
	if record.Backend != "ssh" || record.SSHHost == "" || !record.Importable {
		return nil, errors.New("portable import requires a direct SSH session without managed Nomad or a deploy key; recover a private record instead")
	}
	target, err := backend.New("ssh", map[string]string{"host": record.SSHHost})
	if err != nil {
		return nil, errors.New("invalid SSH host in session export")
	}
	profile := record.Profile
	if profile == remote.ProfileGauntlet {
		profile = ""
	}
	s := &session.Session{
		ID: record.ID, Name: record.Name, Backend: record.Backend, Profile: profile,
		Created: record.Created, Repo: record.Repo, Branch: record.Branch, Base: record.Base,
		Workdir: record.Workdir, Image: record.Image,
	}
	// Direct SSH Provision only normalizes connection fields.
	if err := target.Provision(ctx, s, backend.Env{}); err != nil {
		return nil, err
	}
	return s, nil
}

// By default the decoder accepts duplicate keys, even case-folded ones.
func uniqueExportKeys(data []byte, envelope bool) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return false
		}
		key = strings.ToUpper(key)
		if seen[key] {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if dec.Decode(&value) != nil || (envelope && key == "RECORD" && !uniqueExportKeys(value, false)) {
			return false
		}
	}
	return true
}
