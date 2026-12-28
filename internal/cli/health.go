package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func init() {
	addCommand((*App).health, "health [ID]", "Check profile readiness over SSH.", "health worker", "read_only",
		[]schemaArg{idArg}, str("id"), str("profile"), str("status"), str("check"), schemaField{Name: "exit_code", Type: "integer", Nullable: true})
}

type healthResult struct {
	ID       string `json:"id"`
	Profile  string `json:"profile"`
	Status   string `json:"status"`
	Check    string `json:"check"`
	ExitCode *int   `json:"exit_code"`
}

func (a *App) health(ctx context.Context, args []string) error {
	return a.withTarget(ctx, args, func(s *session.Session) error {
		result, err := probeHealthWith(ctx, s, a.openAgent)
		if err != nil {
			return err
		}
		if a.json {
			return a.emit(result)
		}
		status := result.Status
		if a.styled() {
			status = paint(stateStyle(status), status)
		}
		check := result.Check
		if result.ExitCode != nil {
			check = fmt.Sprintf("exit %d", *result.ExitCode)
		}
		_, err = fmt.Fprintf(a.Out, "%s  %s  %s  %s\n", result.ID, result.Profile, status, check)
		return err
	})
}

func probeHealthWith(ctx context.Context, s *session.Session, openAgent func(context.Context, *vm.VM) (*agent.Client, error)) (healthResult, error) {
	result := healthResult{ID: s.ID, Profile: s.ProfileName(), Status: "unknown", Check: "ssh"}
	pctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	v, err := vm.Probe(pctx, connOf(s))
	if err != nil {
		return result, ctx.Err()
	}
	defer v.Close()
	if !s.Runs() {
		result.Status = "ready"
		return result, ctx.Err()
	}

	result.Check = "workload"
	ag, aerr := openAgentIfEnabled(pctx, openAgent, v)
	if aerr != nil {
		return result, aerr
	}
	if ag != nil {
		defer ag.Close()
		var hr agent.HealthResult
		err := ag.Call(pctx, "health", agent.HealthParams{
			Dir:       sessionDirPath(s),
			Target:    "=sortie-" + s.ID + ":",
			Profile:   cmp.Or(s.Profile, remote.ProfileGauntlet),
			Image:     s.Image,
			Container: "sortie-" + s.ID,
		}, &hr)
		if err == nil {
			result.setAgentState(hr)
			return result, ctx.Err()
		}
		if re, ok := errors.AsType[*agent.RPCError](err); !ok || re.Code != "unsupported" {
			return result, ctx.Err()
		}
	}
	// Without the colon tmux finds no pane for an exact session name, and still exits 0.
	pane := remote.Quote("=sortie-" + s.ID + ":")
	cmd := "sh -c " + remote.Quote(healthCommand) + " sh " + qSessionDir(s) + " " + pane + " " +
		remote.Quote(cmp.Or(s.Profile, remote.ProfileGauntlet)) + " " + remote.Quote(s.Image) + " " + remote.Quote("sortie-"+s.ID)
	raw, err := v.OutputCtx(pctx, cmd)
	if err == nil {
		result.setState(raw)
	}
	return result, ctx.Err()
}

func validHealthPair(status, check string) bool {
	switch status + " " + check {
	case "ready process", "ready container", "ready loopback",
		"starting process", "starting container", "starting loopback", "stopped tmux",
		"unknown process", "unknown tmux", "unknown container", "unknown loopback":
		return true
	}
	return false
}

func (r *healthResult) setAgentState(hr agent.HealthResult) {
	if validHealthPair(hr.Status, hr.Check) && hr.ExitCode == nil {
		r.Status, r.Check, r.ExitCode = hr.Status, hr.Check, nil
		return
	}
	if hr.Check != "exit-code" || hr.ExitCode == nil || *hr.ExitCode < 0 || *hr.ExitCode > 255 {
		return
	}
	code := *hr.ExitCode
	if code == 0 && hr.Status == "succeeded" || code != 0 && hr.Status == "failed" {
		r.Status, r.Check, r.ExitCode = hr.Status, hr.Check, &code
	}
}

func (r *healthResult) setState(raw string) {
	state, detail, _ := strings.Cut(strings.TrimSpace(raw), " ")
	if validHealthPair(state, detail) {
		r.Status, r.Check = state, detail
		return
	}
	if state != "exited" {
		return
	}
	n, err := strconv.ParseUint(detail, 10, 8)
	if err != nil {
		return
	}
	code := int(n)
	r.Status, r.Check, r.ExitCode = "failed", "exit-code", &code
	if code == 0 {
		r.Status = "succeeded"
	}
}

// Search only this session's pane or container. Keep process arguments on the guest.
const healthCommand = `LC_ALL=C; export LC_ALL
dir=$1 target=$2 profile=$3 image=$4 container=$5
finished() {
    [ -f "$dir/exit-code" ] || return 1
    printf 'exited %s\n' "$(head -c 8 "$dir/exit-code")"
}
finished && exit 0
command -v tmux >/dev/null || { echo "unknown tmux"; exit 0; }
pane=$(tmux display-message -p -t "$target" '#{pane_pid}' 2>/dev/null)
case "$pane" in
    '') finished || echo "stopped tmux"; exit 0 ;;
    0|*[!0-9]*) echo "unknown tmux"; exit 0 ;;
esac
root=$pane
if [ -n "$image" ]; then
    root=$(docker inspect --type container --format '{{.State.Pid}}' "$container" 2>/dev/null ||
        sudo -n docker inspect --type container --format '{{.State.Pid}}' "$container" 2>/dev/null) || {
        finished || echo "unknown container"; exit 0
    }
    case "$root" in
        0) finished || echo "starting container"; exit 0 ;;
        ''|*[!0-9]*) echo "unknown container"; exit 0 ;;
    esac
fi
case "$profile" in
    gauntlet) want='^gauntlet$' ;;
    bench|geekbench) want='^(profile|python[0-9.]*)$' ;;
    blender) want='^blender$' ;;
    ghrunner) want='^Runner[.]Listener$' ;;
    k0s) want='^kubelet$' ;;
    nomad) want='^nomad$' ;;
    paseo) want='^paseo-bun$' ;;
    *)
        if [ -n "$image" ]; then
            finished || echo "ready container"
            exit 0
        fi
        root=$(head -c 20 "$dir/profile.pid" 2>/dev/null)
        case "$root" in
            ''|0|*[!0-9]*) finished || echo "starting process"; exit 0 ;;
        esac
        want='.'
        ;;
esac
processes=$(ps -e -o pid= -o ppid= -o stat= -o comm= 2>/dev/null) ||
    { echo "unknown process"; exit 0; }
pids=$(printf '%s\n' "$processes" | awk -v pane="$pane" -v root="$root" -v want="$want" -v image="$image" '
{
    parent[$1]=$2
    if ($3 !~ /^Z/ && $4 ~ want) hit[$1]=1
}
function under(p, ancestor,    depth) {
    for (depth=0; p>0 && depth<1024; depth++) {
        if (p==ancestor) return 1
        p=parent[p]
    }
    return 0
}
END {
    if (image=="" && !under(root,pane)) exit
    for (p in hit) if (under(p,root)) print p
}') || { echo "unknown process"; exit 0; }
if [ -z "$pids" ]; then
    finished || echo "starting process"
    exit 0
fi
state='ready process'
case "$profile" in
    k0s|nomad|paseo)
        state='unknown loopback'
        if command -v ss >/dev/null; then
            sockets=$(ss -H -ltnp 2>/dev/null)
            if [ "$profile" != paseo ]; then
                privileged=$(sudo -n ss -H -ltnp 2>/dev/null) && sockets=$privileged
            fi
            ports=$(printf '%s\n' "$sockets" | awk -v pids="$pids" '
                BEGIN {n=split(pids,pid)}
                $4 ~ /^127[.]0[.]0[.]1:[0-9]+$/ {
                    for (i=1;i<=n;i++) if (index($0,"pid=" pid[i] ",")) {
                        sub(/^.*:/,"",$4); print $4; break
                    }
                }')
            if [ "$profile" = paseo ]; then
                [ -z "$ports" ] || state='ready loopback'
            elif command -v curl >/dev/null; then
                case "$profile" in
                    k0s) port=10248 path=/healthz ;;
                    nomad) port=4646 path='/v1/agent/health?type=client' ;;
                esac
                case " $(printf '%s' "$ports" | tr '\n' ' ') " in
                    *" $port "*)
                        state='starting loopback'
                        if curl -qfsS --noproxy '*' --max-time 2 -o /dev/null "http://127.0.0.1:$port$path"; then
                            state='ready loopback'
                        fi ;;
                esac
            fi
        fi ;;
esac
finished || printf '%s\n' "$state"`
