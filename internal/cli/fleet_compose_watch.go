package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
	"golang.org/x/crypto/ssh"
)

func (a *App) composeWatch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose watch", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "manifest `path`")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	template := fs.String("template", "", "use the saved manifest `NAME` instead of --file")
	interval := durationFlag(fs, "interval", 2*time.Second, "time between sync passes")
	once := fs.Bool("once", false, "run one sync pass and exit")
	a.setUsage(fs, "sortie compose watch [OPTIONS] SERVICE LOCAL REMOTE", "Sync changed files to existing replicas over SSH.\n\nExample: sortie compose watch worker ./src '~/src'")
	operands, help, err := a.parseExact(fs, args, 3, "watch expects SERVICE LOCAL REMOTE")
	if help || err != nil {
		return err
	}
	name, local, dst := operands[0], operands[1], operands[2]
	if err := checkInterval(*interval); err != nil {
		return err
	}
	fileSet := flagWasSet(fs, "file", "f")
	intervalSet := flagWasSet(fs, "interval")
	if *once && intervalSet {
		return usageErrf("--interval cannot be combined with --once")
	}
	if !session.ValidName(name) {
		return usageErrf("invalid SERVICE (%s)", nameRules)
	}
	if local == "" {
		return usageErrf("watch needs a nonempty LOCAL path")
	}
	if !validSyncPath(dst) {
		return usageErrf("REMOTE expects a remote file or subdirectory")
	}
	if err := a.composeSource(file, *template, fileSet); err != nil {
		return err
	}
	cfg, err := readCompose(*file)
	if err != nil {
		return err
	}
	if _, ok := cfg.Services[name]; !ok {
		return usageErrf("unknown Compose service%s", didYouMean(name, slices.Sorted(maps.Keys(cfg.Services))))
	}
	if _, err := os.Lstat(local); err != nil {
		return textbound.RedactFSErr(err)
	}
	conns := make(map[string]*watchConn)
	defer func() {
		for id, c := range conns {
			c.v.Close()
			delete(conns, id)
		}
	}()
	const composeWatchDriftEvery = 30 * time.Second
	synced := make(map[string]watchSyncedState)
	sameTree := func(prev watchSyncedState, dirs []string, files []syncLocalFile) bool {
		if len(prev.dirs) != len(dirs) || len(prev.files) != len(files) {
			return false
		}
		for i := range dirs {
			if prev.dirs[i] != dirs[i] {
				return false
			}
		}
		for i := range files {
			if prev.files[i].rel != files[i].rel || prev.files[i].sum != files[i].sum || prev.files[i].exec != files[i].exec {
				return false
			}
		}
		return true
	}
	dstClean := path.Clean(dst)
	for {
		targets, err := a.composeWatchTargets(cfg, name)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			return fmt.Errorf("no active sessions for Compose service %s", name)
		}
		pruneWatchConns(conns, targets)
		pruneSyncedState(synced, targets)
		dirs, files, err := collectSyncLocal(ctx, local, dstClean)
		if err != nil {
			return err
		}
		now := a.now()
		results := make([]outcome, 0, len(targets))
		for _, s := range targets {
			conn := connOf(s)
			if !*once {
				if prev, ok := synced[s.ID]; ok && prev.conn == conn && now.Sub(prev.at) < composeWatchDriftEvery && sameTree(prev, dirs, files) {
					continue
				}
			}
			r := outcome{Target: s.Name, ID: s.ID, stream: !*once}
			n, err := a.syncWatchSession(ctx, conns, s, dstClean, dirs, files)
			if err != nil {
				delete(synced, s.ID)
				r.Code = 1
				r.Output = textbound.SingleLine(textbound.RedactHome(err.Error()))
			} else {
				synced[s.ID] = watchSyncedState{conn: conn, at: now, dirs: dirs, files: files}
				if *once || n > 0 {
					r.Output = "uploaded " + plural(n, "file")
				}
			}
			if r.Output != "" {
				results = append(results, r)
			}
		}
		if len(results) > 0 {
			if err := a.fleetResults(ctx, results, false, ""); err != nil {
				return err
			}
		}
		if *once {
			return ctx.Err()
		}
		if err := a.sleep(ctx, *interval); err != nil {
			return err
		}
	}
}

func (a *App) composeWatchTargets(cfg composeSpec, name string) ([]*session.Session, error) {
	st, err := a.readFleetState(cfg)
	if err != nil {
		return nil, err
	}
	jobs, err := cfg.plan(st, false)
	if err != nil {
		return nil, err
	}
	all, err := a.Store.List()
	if err != nil {
		return nil, err
	}
	current := st.current(all)
	var targets []*session.Session
	for _, j := range jobs {
		if j.service != name || !cfg.active(st, j) {
			continue
		}
		head, ambiguous := reconcileHead(j, current)
		if ambiguous {
			return nil, fmt.Errorf("%s: conflicting worker records", j.run.name)
		}
		if head != nil && head.Addr != "" {
			targets = append(targets, head)
		}
	}
	return targets, nil
}

type watchConn struct {
	conn vm.Conn
	v    *vm.VM
}

type watchSyncedState struct {
	conn  vm.Conn
	at    time.Time
	dirs  []string
	files []syncLocalFile
}

func pruneSyncedState(synced map[string]watchSyncedState, targets []*session.Session) {
	keep := make(map[string]vm.Conn, len(targets))
	for _, s := range targets {
		keep[s.ID] = connOf(s)
	}
	for id, st := range synced {
		if conn, ok := keep[id]; !ok || conn != st.conn {
			delete(synced, id)
		}
	}
}

func pruneWatchConns(conns map[string]*watchConn, targets []*session.Session) {
	keep := make(map[string]vm.Conn, len(targets))
	for _, s := range targets {
		keep[s.ID] = connOf(s)
	}
	for id, c := range conns {
		if conn, ok := keep[id]; !ok || conn != c.conn {
			c.v.Close()
			delete(conns, id)
		}
	}
}

func (a *App) syncWatchSession(ctx context.Context, conns map[string]*watchConn, s *session.Session, dst string, dirs []string, files []syncLocalFile) (int, error) {
	conn := connOf(s)
	c := conns[s.ID]
	reused := c != nil
	if c == nil {
		v, err := a.dialVM(ctx, s)
		if err != nil {
			return 0, err
		}
		c = &watchConn{conn: conn, v: v}
		conns[s.ID] = c
	}
	n, err := syncCollectedWith(ctx, c.v, dst, dirs, files, nil)
	if err == nil {
		return n, nil
	}
	isTransport := func(err error) bool {
		_, usage := errors.AsType[usageError](err)
		_, exit := errors.AsType[*ssh.ExitError](err)
		return err != nil && !usage && !exit
	}
	transportErr := isTransport(err)
	if transportErr {
		c.v.Close()
		delete(conns, s.ID)
	}
	if !reused || !transportErr || ctx.Err() != nil {
		return n, err
	}
	v, derr := a.dialVM(ctx, s)
	if derr != nil {
		return 0, derr
	}
	c = &watchConn{conn: conn, v: v}
	conns[s.ID] = c
	n, err = syncCollectedWith(ctx, c.v, dst, dirs, files, nil)
	if isTransport(err) {
		c.v.Close()
		delete(conns, s.ID)
	}
	return n, err
}
