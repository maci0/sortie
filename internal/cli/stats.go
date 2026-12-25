package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).stats, statsUsage,
		"Sample Linux CPU, memory, disk and network counters over SSH. JSON streams one sample per line. Press Ctrl-C to stop streaming.",
		"stats --watch --all", "read_only", []schemaArg{
			idArg,
			{Name: "--all", Short: "-a", Type: "boolean", Description: "sample all saved sessions"},
			{Name: "--no-stream", Type: "boolean", Description: "sample once per session and exit"},
			{Name: "--watch", Type: "boolean", Description: statsWatchHelp},
		}, str("id"), integer("cpu_percent"), integer("memory_used_kib"), integer("memory_total_kib"),
		integer("disk_used_kib"), integer("disk_total_kib"), integer("rx_bytes"), integer("tx_bytes"))
}

const statsUsage = "stats [--watch | --no-stream] [ID | --all]"
const statsWatchHelp = "refresh a terminal dashboard; stream normally with redirected output or JSON"

const sampleLinux = `set -e
cpu() { awk '/^cpu / {printf "%.0f %.0f\n",$2+$3+$4+$5+$6+$7+$8+$9,$5+$6;exit}' /proc/stat; }
before=$(cpu); sleep 1; after=$(cpu)
awk -v a="$before" -v b="$after" 'BEGIN{split(a,x);split(b,y);d=y[1]-x[1];if(d<=0)exit 1;printf "%.0f\n",100*(1-(y[2]-x[2])/d)}'
awk '/^MemTotal:/ {t=$2} /^MemAvailable:/ {a=$2;ok=1} END{if(!ok||!t)exit 1; printf "%.0f %.0f\n",t-a,t}' /proc/meminfo
df -Pk / | awk 'NR==2 {print $3,$2}'
awk 'NR>2 {sub(/^ */,""); i=index($0,":"); if(i>0 && substr($0,1,i)!="lo:"){split(substr($0,i+1),f," "); r+=f[1]; t+=f[9]}} END{printf "%.0f %.0f\n",r,t}' /proc/net/dev`

const statsStreamSetup = `_p=''
_read_proc() {
awk -v prev="$1" '
FILENAME=="/proc/stat" && /^cpu / {
    tot=$2+$3+$4+$5+$6+$7+$8+$9; idle=$5+$6; has_cpu=1
}
FILENAME=="/proc/meminfo" && /^MemTotal:/ { mt=$2 }
FILENAME=="/proc/meminfo" && /^MemAvailable:/ { ma=$2; has_mem=1 }
FILENAME=="/proc/net/dev" && FNR>2 {
    sub(/^ */,""); i=index($0,":")
    if (i>0 && substr($0,1,i)!="lo:") {
        split(substr($0,i+1),f," "); rx+=f[1]; tx+=f[9]
    }
}
END {
    if (!has_cpu || !has_mem || !mt) exit 1
    if (prev=="") { printf "INIT %.0f %.0f\n", tot, idle; exit 0 }
    split(prev, x)
    d = tot - x[1]
    if (d <= 0) { printf "ZERO %.0f %.0f\n", tot, idle; exit 0 }
    c = 100 * (1 - (idle - x[2]) / d)
    if (c < 0.5) c = 0
    if (c > 100) c = 100
    printf "OK %.0f %.0f %.0f %.0f %.0f %.0f %.0f\n", tot, idle, c, mt-ma, mt, rx, tx
}' /proc/stat /proc/meminfo /proc/net/dev
}`

const statsStreamBody = `if [ -z "$_p" ]; then
    _r=$(_read_proc "") && case "$_r" in
        INIT\ *) _p=${_r#INIT }; sleep 1 ;;
        *) false ;;
    esac
else
    true
fi &&
_df=$(df -Pk / | awk 'NR==2 {print $3,$2; ok=1} END{if(!ok)exit 1}') &&
_r=$(_read_proc "$_p") &&
case "$_r" in
    ZERO\ *) _p=${_r#ZERO }; sleep 1 && _r=$(_read_proc "$_p") ;;
esac &&
case "$_r" in
    OK\ *)
        set -- $_r
        _p="$2 $3"
        printf '%s %s %s %s %s %s %s\n' "$4" "$5" "$6" "${_df%% *}" "${_df#* }" "$7" "$8" ;;
    *) false ;;
esac`

func (a *App) stats(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	once := fs.Bool("no-stream", false, "one sample per session and exit")
	all := fs.Bool("all", false, "sample all saved sessions")
	fs.BoolVar(all, "a", false, "short for --all")
	watch := fs.Bool("watch", false, statsWatchHelp)
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *watch && *once {
		return usageErrf("stats --watch cannot be combined with --no-stream")
	}
	if *all && len(ids) != 0 {
		return usageErrf("stats --all cannot take an ID")
	}
	if *watch && a.statsTerminal() {
		if *all {
			return a.watchStats(ctx, a.Store.List, statsTerminalSize)
		}
		return a.withTarget(ctx, ids, func(s *session.Session) error {
			return a.watchStats(ctx, func() ([]*session.Session, error) {
				return []*session.Session{s}, nil
			}, statsTerminalSize)
		})
	}
	if !*all {
		return a.withTarget(ctx, ids, func(s *session.Session) error {
			v, err := a.dialVM(ctx, s)
			if err != nil {
				return err
			}
			defer v.Close()
			if agentEnabled() {
				ag, aerr := a.openAgent(ctx, v)
				if aerr != nil {
					return aerr
				}
				if ag != nil {
					defer ag.Close()
					for {
						var res agent.StatsResult
						if err := ag.Call(ctx, "stats", nil, &res); err != nil {
							return err
						}
						sampleErr, writeErr := a.writeSample(s.ID, statsAgentLine(res))
						if err = errors.Join(sampleErr, writeErr); err != nil || *once {
							return err
						}
						if err = a.sleep(ctx, time.Second); err != nil {
							return err
						}
					}
				}
			}
			if *once {
				raw, err := v.OutputCtx(ctx, sampleLinux)
				if err != nil {
					return err
				}
				sampleErr, writeErr := a.writeSample(s.ID, raw)
				return errors.Join(sampleErr, writeErr)
			}
			st, err := v.OpenStream(ctx, statsStreamSetup, statsStreamBody)
			if err != nil {
				return err
			}
			defer st.Close()
			for {
				raw, err := st.Call(ctx, "")
				if err != nil {
					return err
				}
				sampleErr, writeErr := a.writeSample(s.ID, raw)
				if err = errors.Join(sampleErr, writeErr); err != nil {
					return err
				}
				if err = a.sleep(ctx, time.Second); err != nil {
					return err
				}
			}
		})
	}
	var pool *statsPool
	if !*once {
		pool = newStatsPool()
		pool.openAgent = a.openAgent
		defer pool.closeAll()
	}
	for {
		sessions, err := a.readableSessions()
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			a.note("no sessions")
			return nil
		}
		failed := false
		err = statsRound(ctx, pool, sessions, func(id, raw string, sampleErr error) error {
			var writeErr error
			if sampleErr == nil {
				sampleErr, writeErr = a.writeSample(id, raw)
			}
			if sampleErr != nil {
				a.writeErrLocked(fmt.Sprintf("warning: %s: stats unavailable\n", id))
				failed = true
			}
			return writeErr
		})
		if err != nil {
			return err
		}
		if *once {
			if failed {
				return errors.New("stats unavailable for one or more sessions")
			}
			return nil
		}
		if err = a.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

// unreadable words the error of a session list that lacks the records it names, as ls does.
func unreadable(err error) string {
	return "warning: " + textbound.SingleLine(textbound.RedactHome(err.Error()))
}

func statsAgentLine(r agent.StatsResult) string {
	return fmt.Sprintf("%d %d %d %d %d %d %d", r.CPUPercent, r.MemoryUsedKiB, r.MemoryTotalKiB, r.DiskUsedKiB, r.DiskTotalKiB, r.RxBytes, r.TxBytes)
}

type statsConn struct {
	conn vm.Conn
	v    *vm.VM
	st   *vm.Stream
	ag   *agent.Client
}

func (c *statsConn) close() {
	if c.ag != nil {
		c.ag.Close()
	}
	if c.st != nil {
		c.st.Close()
	}
	c.v.Close()
}

type statsPool struct {
	openAgent func(context.Context, *vm.VM) (*agent.Client, error)
	mu        sync.Mutex
	conns     map[string]*statsConn
}

func newStatsPool() *statsPool {
	return &statsPool{conns: make(map[string]*statsConn)}
}

func (p *statsPool) prune(sessions []*session.Session) {
	keep := make(map[string]vm.Conn, len(sessions))
	for _, s := range sessions {
		keep[s.ID] = connOf(s)
	}
	var drop []*statsConn
	p.mu.Lock()
	for id, c := range p.conns {
		if conn, ok := keep[id]; !ok || conn != c.conn {
			drop = append(drop, c)
			delete(p.conns, id)
		}
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *statsPool) take(id string, conn vm.Conn) *statsConn {
	p.mu.Lock()
	c := p.conns[id]
	if c != nil {
		delete(p.conns, id)
	}
	p.mu.Unlock()
	if c != nil && c.conn != conn {
		c.close()
		return nil
	}
	return c
}

func (p *statsPool) put(id string, c *statsConn) {
	p.mu.Lock()
	old := p.conns[id]
	p.conns[id] = c
	p.mu.Unlock()
	if old != nil {
		old.close()
	}
}

func (p *statsPool) closeAll() {
	p.mu.Lock()
	drop := make([]*statsConn, 0, len(p.conns))
	for id, c := range p.conns {
		drop = append(drop, c)
		delete(p.conns, id)
	}
	p.mu.Unlock()
	for _, c := range drop {
		c.close()
	}
}

func (p *statsPool) sample(ctx context.Context, s *session.Session) (string, error) {
	pctx, stop := context.WithTimeout(ctx, versionProbeTimeout)
	defer stop()
	conn := connOf(s)
	if c := p.take(s.ID, conn); c != nil {
		if c.ag != nil {
			var res agent.StatsResult
			err := c.ag.Call(pctx, "stats", nil, &res)
			if _, rpcErr := errors.AsType[*agent.RPCError](err); err == nil || rpcErr {
				p.put(s.ID, c)
				if err != nil {
					return "", err
				}
				return statsAgentLine(res), nil
			}
		} else {
			raw, err := c.st.Call(pctx, "")
			if _, exited := errors.AsType[*vm.StreamExitError](err); err == nil || exited {
				p.put(s.ID, c)
				return raw, err
			}
		}
		c.close()
		if pctx.Err() != nil {
			return "", pctx.Err()
		}
	}
	v, err := vm.Probe(pctx, conn)
	if err != nil {
		return "", err
	}
	if p.openAgent != nil && agentEnabled() {
		ag, aerr := p.openAgent(pctx, v)
		if aerr != nil {
			v.Close()
			return "", aerr
		}
		if ag != nil {
			var res agent.StatsResult
			err := ag.Call(pctx, "stats", nil, &res)
			if _, rpcErr := errors.AsType[*agent.RPCError](err); err == nil || rpcErr {
				p.put(s.ID, &statsConn{conn: conn, v: v, ag: ag})
				if err != nil {
					return "", err
				}
				return statsAgentLine(res), nil
			}
			ag.Close()
			v.Close()
			return "", err
		}
	}
	st, err := v.OpenStream(pctx, statsStreamSetup, statsStreamBody)
	if err != nil {
		v.Close()
		return "", err
	}
	raw, err := st.Call(pctx, "")
	if _, exited := errors.AsType[*vm.StreamExitError](err); err == nil || exited {
		p.put(s.ID, &statsConn{conn: conn, v: v, st: st})
		return raw, err
	}
	st.Close()
	v.Close()
	return "", err
}

func statsRound(ctx context.Context, pool *statsPool, sessions []*session.Session, report func(id, raw string, sampleErr error) error) (err error) {
	if pool != nil {
		pool.prune(sessions)
	}
	type result struct {
		id, raw string
		err     error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan *session.Session)
	results := make(chan result)
	var wg sync.WaitGroup
	for range min(listProbes, len(sessions)) {
		wg.Go(func() {
			for s := range jobs {
				var raw string
				var err error
				if pool != nil {
					raw, err = pool.sample(ctx, s)
				} else {
					pctx, stop := context.WithTimeout(ctx, versionProbeTimeout)
					var v *vm.VM
					v, err = vm.Probe(pctx, connOf(s))
					if err == nil {
						raw, err = v.OutputCtx(pctx, sampleLinux)
						v.Close()
					}
					stop()
				}
				select {
				case results <- result{s.ID, raw, err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
		defer func() {
			close(jobs)
			wg.Wait()
			close(results)
		}()
		for _, s := range sessions {
			select {
			case jobs <- s:
			case <-ctx.Done():
				return
			}
		}
	}()
	for r := range results {
		if ctx.Err() != nil || err != nil {
			continue
		}
		if err = report(r.id, r.raw, r.err); err != nil {
			cancel()
		}
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

var statKeys = [...]string{"cpu_percent", "memory_used_kib", "memory_total_kib", "disk_used_kib", "disk_total_kib", "rx_bytes", "tx_bytes"}

func (a *App) writeSample(id, raw string) (sampleErr, writeErr error) {
	fields, err := parseStats(raw)
	if err != nil {
		return err, nil
	}
	if a.json {
		sample := map[string]any{"id": id}
		for i, n := range fields {
			sample[statKeys[i]] = n
		}
		return nil, a.emit(sample)
	}
	_, err = fmt.Fprintln(a.Out, statsLine(id, fields))
	return nil, err
}

func parseStats(raw string) ([len(statKeys)]uint64, error) {
	var sample [len(statKeys)]uint64
	fields := strings.Fields(raw)
	if len(fields) != len(statKeys) {
		return sample, errors.New("missing Linux metrics")
	}
	for i, x := range fields {
		n, err := strconv.ParseUint(x, 10, 64)
		if err != nil || i == 0 && n > 100 {
			return sample, errors.New("invalid Linux reading")
		}
		sample[i] = n
	}
	return sample, nil
}

func statsLine(id string, fields [len(statKeys)]uint64) string {
	return fmt.Sprintf("%s  CPU %d%%  RAM %d/%d KiB  disk %d/%d KiB  RX/TX %d/%d B",
		id, fields[0], fields[1], fields[2], fields[3], fields[4], fields[5], fields[6])
}
