package cli

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/stall"
	"github.com/maci0/sortie/internal/textbound"
)

const nomadVersion = "2.1.1"
const nomadHTTP = "http://127.0.0.1:4646"

func init() {
	addCommand((*App).nomad, "nomad start|status|logs|stop", "Manage Sortie's local Nomad server. Stop requires no saved managed workers, live clients or unfinished jobs. SORTIE_NOMAD_MODE is auto (default), external or off. Start uses SORTIE_NOMAD_IP or Tailscale, and SORTIE_NOMAD_IDLE sets the idle time before shutdown (default 10m). Optional verified TLS uses SORTIE_NOMAD_TLS_DIR. Add SORTIE_NOMAD_TOKEN_FILE to enable ACLs.", "nomad status", "idempotent", []schemaArg{{Name: "ACTION", Type: "string", Required: true, Enum: []string{"start", "status", "logs", "stop"}, Description: "managed server operation"}}, optStr("status"), optStr("http"), optStr("rpc"), optStr("logs"))
}

type nomadResult struct {
	Status string
	HTTP   string
	RPC    string
	Logs   *string
}

var errManagedNomad = errors.New("managed Nomad requires Linux or macOS; use external mode")

func (a *App) nomad(ctx context.Context, args []string) error {
	action := first(args)
	switch action {
	case "start", "status", "logs", "stop":
		if len(args) != 1 {
			return usageErrf("nomad %s takes no arguments", action)
		}
	default:
		return a.badAction("nomad", "start, status, logs or stop", args)
	}
	var result nomadResult
	var err error
	switch action {
	case "start":
		if mode := strings.ToLower(strings.TrimSpace(os.Getenv("SORTIE_NOMAD_MODE"))); mode == "external" {
			return errors.New("SORTIE_NOMAD_MODE=external disables the local Nomad server; unset it or set auto to start one")
		} else if mode == "off" {
			return errors.New("Nomad is disabled by SORTIE_NOMAD_MODE=off")
		}
		var ip string
		ip, err = nomadIP("")
		if err == nil {
			err = a.ensureNomad(ctx, ip)
		}
		if err == nil {
			var security nomadSecurity
			security, err = readNomadSecurity(filepath.Join(a.Store.Dir, "nomad"))
			result = nomadResult{Status: "running", HTTP: security.address(), RPC: ip + ":4647"}
		}
	case "status", "stop":
		result, err = a.nomadControl(ctx, action == "stop")
	case "logs":
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
			return errManagedNomad
		}
		var log string
		log, err = nomadLogs(filepath.Join(a.Store.Dir, "nomad", "server.log"))
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("no Nomad server log; run sortie nomad start")
		}
		result.Logs = &log
	}
	if err != nil {
		return err
	}
	if a.json {
		nullable := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		return a.emit(map[string]*string{"status": nullable(result.Status), "http": nullable(result.HTTP), "rpc": nullable(result.RPC), "logs": result.Logs})
	}
	if result.Logs != nil {
		_, err = io.WriteString(a.Out, *result.Logs)
	} else if args[0] == "start" {
		_, err = fmt.Fprintf(a.Out, "HTTP %s  RPC %s\n", result.HTTP, result.RPC)
	} else if result.HTTP != "" {
		_, err = fmt.Fprintf(a.Out, "%s  HTTP %s  RPC %s\n", result.Status, result.HTTP, result.RPC)
	} else {
		_, err = fmt.Fprintln(a.Out, result.Status)
	}
	return err
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func nomadIP(servers string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SORTIE_NOMAD_MODE"))) {
	case "", "auto":
		if servers != "" {
			return "", nil
		}
	case "external":
		if servers == "" {
			return "", errors.New("external Nomad mode needs NOMAD_SERVERS in the worker env file")
		}
		return "", nil
	case "off":
		return "", errors.New("Nomad is disabled by SORTIE_NOMAD_MODE=off; use a direct SSH profile")
	default:
		return "", errors.New("SORTIE_NOMAD_MODE must be auto, external or off")
	}
	wanted := strings.TrimSpace(os.Getenv("SORTIE_NOMAD_IP"))
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || (wanted == "" && iface.Name != "tailscale0") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr()
			if ip.Is4() && (wanted == "" && tailnet.Contains(ip) || wanted == ip.String() && (ip.IsPrivate() || ip.IsLoopback() || tailnet.Contains(ip))) {
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("set SORTIE_NOMAD_IP to a local trusted private IPv4 address reachable by workers, or supply NOMAD_SERVERS in the env file")
}

func nomadIdle() (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv("SORTIE_NOMAD_IDLE"))
	if v == "" {
		return 10 * time.Minute, nil
	}
	d, err := parseDuration(v)
	if err != nil || d < time.Second {
		return 0, errors.New("SORTIE_NOMAD_IDLE must be a duration of at least 1s; " + durationUnits)
	}
	return d, nil
}

func nomadPath(dir string) string {
	return filepath.Join(dir, "nomad-"+nomadVersion+"-"+runtime.GOOS+"_"+runtime.GOARCH)
}

func nomadBinary(ctx context.Context, dir string) (string, error) {
	target := runtime.GOOS + "_" + runtime.GOARCH
	sum := map[string]string{
		"linux_amd64":  "073084f7690fdaea756ff1eff8b669b25c3a6c17778f19ae0c47606973ed3f39",
		"linux_arm64":  "ed7222af2f9b924262a8c4e053688ad9e7a7c82fa9485d6d147261072b3b8d50",
		"darwin_amd64": "c63035fb9d8fa760189a664d7e25a1083d6f5dcf520060b454ace263f779ef0e",
		"darwin_arm64": "5aa9e30a8649608b790daad92177a40e7ca0109b03205a587ede9850811d1a77",
	}[target]
	if sum == "" {
		return "", fmt.Errorf("no managed Nomad binary for %s; use external mode", target)
	}
	bin := nomadPath(dir)
	if st, err := os.Lstat(bin); err == nil && st.Mode().IsRegular() && st.Mode()&0100 != 0 {
		return bin, nil
	}
	url := "https://releases.hashicorp.com/nomad/" + nomadVersion + "/nomad_" + nomadVersion + "_" + target + ".zip"
	watch, ctx := stall.New(ctx, time.Minute)
	defer watch.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", watch.Err(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("Nomad download: HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(watch.Reader(resp.Body), 256<<20))
	if err != nil {
		return "", watch.Err(err)
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != sum {
		return "", errors.New("Nomad archive checksum mismatch")
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return "", err
	}
	src, err := z.Open("nomad")
	if err != nil {
		return "", err
	}
	defer src.Close()
	out, err := os.CreateTemp(dir, "install-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, src)
	// A later start trusts any executable at bin, so a crash must not leave a short one there.
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return "", err
	}
	if err = os.Chmod(out.Name(), 0700); err != nil {
		return "", err
	}
	return bin, os.Rename(out.Name(), bin)
}

func nomadLogs(path string) (string, error) {
	f, err := textbound.OpenNoFollowRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	const limit = 1 << 20
	if _, err := f.Seek(max(0, info.Size()-limit), io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return string(data), err
}
