//go:build unix

package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const supervisor = "sortie-nomad-supervisor"

var localNomad = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func openNomadClient(dir string) (*http.Client, nomadSecurity, error) {
	security, err := readNomadSecurity(dir)
	if err != nil {
		return nil, security, err
	}
	client, err := security.client(localNomad)
	if err != nil {
		return nil, security, err
	}
	return client, security, nil
}

func nomadReader(client *http.Client) func(string, any) bool {
	return func(path string, v any) bool { return nomadReadAPI(context.Background(), client, path, v) == nil }
}

func nomadReadAPI(ctx context.Context, client *http.Client, path string, v any) error {
	return nomadAPI(ctx, client, http.MethodGet, path, nil, v)
}

// nomadHTTPError is an answer other than 200. reason is Nomad's own text, sanitized.
type nomadHTTPError struct {
	path   string
	status int
	reason string
}

func (e nomadHTTPError) Error() string {
	if e.reason == "" {
		return fmt.Sprintf("Nomad API %s: HTTP %d", e.path, e.status)
	}
	return fmt.Sprintf("%s (HTTP %d)", e.reason, e.status)
}

func nomadReason(body io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(body, textbound.ErrorSnippetBytes))
	return textbound.SingleLine(string(b))
}

// nomadMissing replaces a 404 with a message that names what Nomad does not have.
func nomadMissing(err error, format string, args ...any) error {
	if e, ok := errors.AsType[nomadHTTPError](err); ok && e.status == http.StatusNotFound {
		return fmt.Errorf(format, args...)
	}
	return err
}

func nomadAPI(ctx context.Context, client *http.Client, method, path string, body io.Reader, v any) error {
	address := nomadHTTP
	if _, secure := client.Transport.(*secureNomadTransport); secure {
		address = nomadHTTPS
	}
	req, err := http.NewRequestWithContext(ctx, method, address+"/v1/"+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := client.Do(req)
	if err != nil {
		return nomadUnavailable{err}
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		var err error = nomadHTTPError{path, r.StatusCode, nomadReason(r.Body)}
		if r.StatusCode == http.StatusTooManyRequests || r.StatusCode >= 500 {
			return nomadUnavailable{err}
		}
		return err
	}
	if r.Header.Get("X-Nomad-NextToken") != "" {
		return errors.New("incomplete Nomad API response")
	}
	if v == nil {
		return nil
	}
	const limit = 64 << 20 // about 3 KB per allocation of a job
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nomadUnavailable{err}
	}
	if len(data) > limit {
		return errors.New("Nomad API response exceeds size limit")
	}
	return json.Unmarshal(data, v)
}

func nomadLeader(name string, read func(string, any) bool) string {
	var agent struct{ Config struct{ NodeName string } }
	var leader string
	if name == "" || !read("agent/self", &agent) || agent.Config.NodeName != name || !read("status/leader", &leader) {
		return ""
	}
	ip, port, err := net.SplitHostPort(leader)
	if err != nil || net.ParseIP(ip).To4() == nil || port != "4647" {
		return ""
	}
	return leader
}

// Nomad takes its leader address from the advertised Serf address, so that must
// be ip too: startup waits for a leader at ip:4647. Serf still listens on
// loopback only.
func nomadServerConfig(ip string) string {
	return fmt.Sprintf(`bind_addr = "127.0.0.1"
addresses {
  rpc = %q
}
advertise {
  http = "127.0.0.1"
  rpc = %q
  serf = %q
}
server {
  enabled = true
  bootstrap_expect = 1
}
`, ip, ip, ip)
}

// The directory lock serializes starts with the final idle check. The supervisor
// inherits the lease lock on fd 3 and holds it until Nomad exits.
func (a *App) ensureNomad(ctx context.Context, ip string) error {
	idle, err := nomadIdle()
	if err != nil {
		return err
	}
	dir := filepath.Join(a.Store.Dir, "nomad")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockInstallDir(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	security, err := startNomadSecurity(dir)
	if err != nil {
		return err
	}
	client, err := security.client(localNomad)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	read := nomadReader(client)
	lease := filepath.Join(dir, "lease")
	f, err := os.OpenFile(lease, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		if running, err := readNomadSecurity(dir); err != nil {
			return err
		} else if running != security {
			return errors.New("managed Nomad is running without the TLS or ACL settings in SORTIE_NOMAD_TLS_DIR and SORTIE_NOMAD_TOKEN_FILE; run sortie nomad stop, then start it again")
		}
		if pending, err := nomadStopPending(filepath.Join(dir, nomadStopRequest)); err != nil {
			return err
		} else if pending {
			return errors.New("managed Nomad stop is pending; retry when it finishes")
		}
		data, err := os.ReadFile(lease)
		if err != nil {
			return err
		}
		if nomadLeader(string(data), read) != ip+":4647" {
			return errors.New("managed Nomad server is unavailable or listening on another IP; check nomad/server.log")
		}
		return os.Chtimes(lease, time.Now(), time.Now())
	}
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, nomadStopRequest)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:4646")
	if err != nil {
		return fmt.Errorf("Nomad HTTP port unavailable; use external mode for an existing cluster: %w", err)
	}
	listener.Close()
	_, err = nomadBinary(ctx, dir)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(lease)
	if err != nil {
		return err
	}
	name := string(data)
	if name == "" {
		name = "sortie-" + rand.Text()[:12]
		if err = os.WriteFile(lease, []byte(name), 0600); err != nil {
			return err
		}
	}
	if security.TLSDir != "" {
		if err := security.save(dir); err != nil {
			return err
		}
	}
	if err = os.WriteFile(filepath.Join(dir, "server.hcl"), []byte(nomadServerConfig(ip)+security.hcl()), 0600); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, "server.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	child := exec.Command(exe, name, idle.String())
	child.Args[0] = supervisor
	child.Dir = dir
	child.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir}
	child.ExtraFiles = []*os.File{f}
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Stdout, child.Stderr = log, log
	if err = child.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	bootstrap := security.TokenFile != ""
	stopChild := func() {
		_ = child.Process.Signal(syscall.SIGTERM)
		t := time.NewTimer(16 * time.Second)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
			_ = child.Process.Kill()
			<-done
		}
	}
	for {
		select {
		case <-ctx.Done():
			stopChild()
			return ctx.Err()
		case <-done:
			return fmt.Errorf("Nomad failed to start; check %s/server.log", dir)
		case <-deadline.C:
			stopChild()
			return fmt.Errorf("Nomad was not ready after 30 seconds; check %s/server.log", dir)
		case <-poll.C:
			if nomadLeader(name, read) == ip+":4647" {
				return os.Chtimes(lease, time.Now(), time.Now())
			}
			var leader string
			if bootstrap && read("status/leader", &leader) && leader == ip+":4647" {
				bootstrap = false
				token := client.Transport.(*secureNomadTransport).token
				body, _ := json.Marshal(map[string]string{"BootstrapSecret": token})
				if err := nomadAPI(ctx, client, http.MethodPut, "acl/bootstrap", bytes.NewReader(body), nil); err != nil && nomadLeader(name, read) != ip+":4647" {
					stopChild()
					return fmt.Errorf("managed Nomad ACL bootstrap failed; check the configured token file: %w", err)
				}
			}
		}
	}
}

func nomadBusy(store session.Store, read func(string, any) bool) bool {
	all, err := store.List()
	if err != nil {
		return true
	}
	for _, s := range all {
		if s.NomadIP != "" {
			return true
		}
	}
	var nodes []struct{ Status string }
	var jobs []struct{ Status string }
	if !read("nodes", &nodes) || !read("jobs?namespace=*", &jobs) || nodes == nil || jobs == nil {
		return true
	}
	for _, n := range nodes {
		if n.Status != "down" {
			return true
		}
	}
	for _, j := range jobs {
		if j.Status != "dead" {
			return true
		}
	}
	return false
}

func nomadCommand(dir, name string) *exec.Cmd {
	return exec.Command(nomadPath(dir), "agent", "-config=server.hcl", "-data-dir="+filepath.Join(dir, "data"), "-node="+name, "-log-level=warn")
}

func superviseNomad(ctx context.Context, args []string) int {
	if len(args) != 2 {
		return 1
	}
	idle, err := time.ParseDuration(args[1])
	if err != nil || idle < time.Second {
		return 1
	}
	dir, err := os.Getwd()
	if err != nil {
		return 1
	}
	lease := os.NewFile(3, "lease")
	if lease == nil {
		return 1
	}
	defer lease.Close()
	held, err := lease.Stat()
	if err != nil {
		return 1
	}
	expected, err := os.Stat("lease")
	if err != nil || !os.SameFile(held, expected) {
		return 1
	}
	client, _, err := openNomadClient(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer client.CloseIdleConnections()
	read := nomadReader(client)
	store := session.Store{Dir: filepath.Dir(dir)}
	cmd := nomadCommand(dir, args[0])
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = nomadProcAttr()
	runtime.LockOSThread() // the kernel ties the parent-death signal to the thread that starts Nomad
	if err = cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(min(15*time.Second, idle/2))
	defer ticker.Stop()
	var idleSince time.Time
	stopPoll := time.NewTicker(time.Second)
	defer stopPoll.Stop()
	for {
		select {
		case <-done:
			return 1
		case <-ctx.Done():
		case <-stopPoll.C:
			unlock, ok := acceptNomadStopRequest(ctx, dir, args[0], store)
			if !ok {
				continue
			}
			defer unlock()
			defer os.Remove(filepath.Join(dir, nomadStopRequest))
			defer lease.Close()
		case <-ticker.C:
			if nomadBusy(store, read) {
				idleSince = time.Time{}
				continue
			}
			if idleSince.IsZero() {
				idleSince = time.Now()
			}
			if time.Since(idleSince) < idle {
				continue
			}
			unlock, err := lockInstallDir(ctx, dir)
			if err != nil {
				continue
			}
			info, err := lease.Stat()
			if err != nil || time.Since(info.ModTime()) < idle || nomadBusy(store, read) {
				unlock()
				continue
			}
			defer unlock()
			defer lease.Close()
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return 0
	}
}

func (a *App) secureNomadWorkerReady(ctx context.Context, s *session.Session, security nomadSecurity) (bool, error) {
	client, err := security.client(localNomad)
	if err != nil {
		return false, err
	}
	defer client.CloseIdleConnections()
	dir := filepath.Join(a.Store.Dir, "nomad")
	name, err := os.ReadFile(filepath.Join(dir, "lease"))
	if err != nil {
		return false, err
	}
	if nomadLeader(string(name), nomadReader(client)) != s.NomadIP+":4647" {
		return false, nomadUnavailable{errors.New("the session's managed Nomad server is unavailable")}
	}
	nodeID, _, err := readyNomadNode(ctx, client, s.ID)
	return nodeID != "", err
}
