package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"regexp"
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
	rows := statsStream()
	if *watch && *once {
		return usageErrf("stats --watch cannot be combined with --no-stream")
	}
	if *all && len(ids) != 0 {
		return usageErrf("stats --all cannot take an ID")
	}
	if *watch && a.outTerminal() {
		if *all {
			return a.watchStats(ctx, a.Store.List, outTerminalSize)
		}
		return a.withTarget(ctx, ids, func(s *session.Session) error {
			return a.watchStats(ctx, func() ([]*session.Session, error) {
				return []*session.Session{s}, nil
			}, outTerminalSize)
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
						sampleErr, writeErr := a.writeSample(&rows, s.ID, statsAgentLine(res))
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
				sampleErr, writeErr := a.writeSample(&rows, s.ID, raw)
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
				sampleErr, writeErr := a.writeSample(&rows, s.ID, raw)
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
	warned := map[string]bool{} // sessions without readings, named once until they recover
	return a.watchReadableSessions(ctx, *once, time.Second, func(sessions []*session.Session) (bool, error) {
		failed := false
		err := statsRound(ctx, pool, sessions, func(id, raw string, sampleErr error) error {
			var writeErr error
			if sampleErr == nil {
				sampleErr, writeErr = a.writeSample(&rows, id, raw)
			}
			if sampleErr != nil {
				if !warned[id] {
					a.writeErrLocked(fmt.Sprintf("warning: %s: stats unavailable\n", id))
				}
				failed = true
			}
			warned[id] = sampleErr != nil
			return writeErr
		})
		return failed, err
	}, "stats unavailable for one or more sessions")
}

func (a *App) watchReadableSessions(ctx context.Context, once bool, interval time.Duration, round func([]*session.Session) (bool, error), unavailableMsg string) error {
	for {
		sessions, err := a.readableSessions()
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			a.note("no sessions")
			return nil
		}
		failed, err := round(sessions)
		if err != nil {
			return err
		}
		if once {
			if failed {
				return errors.New(unavailableMsg)
			}
			return nil
		}
		if err = a.sleep(ctx, interval); err != nil {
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

type statsPool struct{ *probePool }

func newStatsPool() *statsPool {
	return &statsPool{newProbePool(probeSpec{
		timeout: versionProbeTimeout,
		agentCall: func(ctx context.Context, ag *agent.Client, _ *session.Session) (string, error) {
			var res agent.StatsResult
			if err := ag.Call(ctx, "stats", nil, &res); err != nil {
				return "", err
			}
			return statsAgentLine(res), nil
		},
		agentKeepErr: func(err error) bool {
			_, ok := errors.AsType[*agent.RPCError](err)
			return ok
		},
		streamSetup: func(*session.Session) string { return statsStreamSetup },
		streamBody:  statsStreamBody,
		streamKeepErr: func(err error) bool {
			_, ok := errors.AsType[*vm.StreamExitError](err)
			return ok
		},
		callOnOpen: true,
	})}
}

func (p *statsPool) sample(ctx context.Context, s *session.Session) (string, error) {
	return p.call(ctx, s, nil)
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

func (a *App) writeSample(rows *table, id, raw string) (sampleErr, writeErr error) {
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
	if a.outWidth() > 0 {
		return nil, a.printRow(rows, append([]string{id}, statsCells(fields)...)...)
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

// statsStream is the table that a terminal shows while samples arrive.
func statsStream() table {
	return table{head: []string{"ID", "CPU", "RAM", "DISK", "RX", "TX"}, right: []int{1, 2, 3, 4, 5}, spare: []int{5, 4, 3, 2}, min: []int{15, 4, 15, 15, 10, 10}}
}

func statsCells(f [len(statKeys)]uint64) []string {
	return []string{fmt.Sprintf("%d%%", f[0]), usedOf(f[1], f[2]), usedOf(f[3], f[4]), byteSize(f[5]), byteSize(f[6])}
}

// statsLine is one sample in redirected output, labeled and padded so that the lines of a stream align.
func statsLine(id string, fields [len(statKeys)]uint64) string {
	return fmt.Sprintf("%s  CPU %3d%%  RAM %-14s  disk %-14s  RX %-9s  TX %s",
		id, fields[0], usedOf(fields[1], fields[2]), usedOf(fields[3], fields[4]), byteSize(fields[5]), byteSize(fields[6]))
}

var statsGap = regexp.MustCompile(` {2,}(RAM|disk|RX|TX) `)

// statsText is a statsLine for a table cell: commas instead of padding.
func statsText(line string) string {
	return strings.Join(strings.Fields(statsGap.ReplaceAllString(line, ", $1 ")), " ")
}
