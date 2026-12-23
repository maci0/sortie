package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoopbackServiceProfiles(t *testing.T) {
	for _, tc := range []struct {
		profile, tool, port, want string
		env                       []string
	}{
		{"redis", "redis-server", "REDIS_PORT", "127.0.0.1\n--port\n12345\n", nil},
		{"jupyter", "jupyter-lab", "JUPYTER_PORT", "--ip=127.0.0.1\n--port=12345\n--ServerApp.port_retries=0\n", []string{"JUPYTER_TOKEN=private value"}},
		{"ollama", "ollama", "OLLAMA_PORT", "host=127.0.0.1:12345\nserve\n", []string{"OLLAMA_HOST=0.0.0.0:80"}},
		{"vllm", "vllm", "VLLM_PORT", "serve\n/models/my model\n--host\n127.0.0.1\n--port\n12345\n", []string{"VLLM_MODEL=/models/my model"}},
		{"code-server", "code-server", "CODE_SERVER_PORT", "--auth\npassword\n--bind-addr\n127.0.0.1:12345\n", []string{"PASSWORD=private value"}},
		{"playwright", "playwright", "PLAYWRIGHT_PORT", "run-server\n--host\n127.0.0.1\n--port\n12345\n", nil},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			home := t.TempDir()
			stub := stubDir(t, map[string]string{tc.tool: `printf 'host=%s\n' "${OLLAMA_HOST:-}"; printf '%s\n' "$@"`})
			script := "profile_" + tc.profile + ".sh"
			env := append(tc.env, tc.port+"=12345")
			r := runProfile(t, script, stub, home, env, nil)
			if r.code != 0 || !strings.Contains(r.stdout, tc.want) || strings.Contains(r.stdout+r.stderr, "private value") {
				t.Fatalf("got %+v, want %q", r, tc.want)
			}
			for _, port := range []string{"0", "65536", "012", "1+2"} {
				r := runProfile(t, script, stub, home, append(tc.env, tc.port+"="+port), nil)
				if r.code != 2 || r.stdout != "" {
					t.Fatalf("invalid port: %+v", r)
				}
			}
			r = runProfile(t, script, stub, home, env, []string{"--host=0.0.0.0"})
			if r.code != 2 || r.stdout != "" {
				t.Fatalf("unexpected argument: %+v", r)
			}
		})
	}
}

func TestPostgresProfile(t *testing.T) {
	home := t.TempDir()
	stub := bashStubDir(t, map[string]string{
		"initdb": `[[ $3 == --auth-local=peer && $4 == --auth-host=scram-sha-256 ]] || exit 4
IFS= read -r password < "${5#--pwfile=}"
[[ $password == 'private value' ]] || exit 5
mkdir -p "$2"
echo 16 > "$2/PG_VERSION"
echo initialized`,
		"postgres": `[[ -z ${POSTGRES_PASSWORD+x} ]] || exit 6
printf '%s\n' "$@"`,
	})
	for i := range 2 {
		r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=private value", "POSTGRES_PORT=15432"}, nil)
		want := "-D\n" + filepath.Join(r.d, "postgres-data") + "\n-h\n127.0.0.1\n-p\n15432\n-k\n\n"
		if i == 0 {
			want = "initialized\n" + want
		}
		if r.code != 0 || r.stdout != want {
			t.Fatalf("run %d: %+v, want %q", i, r, want)
		}
	}
}

// initdb writes PG_VERSION before anything else. A machine that dies during initdb must not leave a
// data directory the next start takes for a finished cluster.
func TestPostgresProfileRetriesKilledInit(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	stub := bashStubDir(t, map[string]string{
		"initdb": `[[ ! -e $2 ]] || exit 3
mkdir -p "$2"
echo 16 > "$2/PG_VERSION"
[[ -n ${CRASH:-} ]] && kill -KILL $PPID $$
echo control > "$2/pg_control"`,
		"postgres": `cat "$2/pg_control"`,
	})
	if r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x", "CRASH=1"}, nil); r.code == 0 {
		t.Fatalf("killed init succeeded: %+v", r)
	}
	if r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x"}, nil); r.code != 0 || r.stdout != "control\n" {
		t.Fatalf("restart after a killed init: %+v", r)
	}
}

func TestRayProfile(t *testing.T) {
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "sess1")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(d, "my job.py")
	if err := os.WriteFile(script, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stub := stubDir(t, map[string]string{
		"unshare": `for flag in --user --map-current-user --net --pid --fork --kill-child --mount-proc --keep-caps; do
  test "$1" = "$flag" || exit 5
  shift
done
exec "$@"`,
		"setpriv": `for flag in --ambient-caps=-all --inh-caps=-all --bounding-set=-all; do
  test "$1" = "$flag" || exit 6
  shift
done
exec "$@"`,
		"ip":      `test "$*" = "link set lo up"`,
		"python3": `printf '%s\n' "$RAY_ADDRESS" "$@"`,
	})
	r := runProfile(t, "profile_ray.sh", stub, home, []string{"RAY_ADDRESS=example.com:6379"}, []string{script, "--label", "my job"})
	if r.code != 0 || r.stdout != "local\n--\n"+script+"\n--label\nmy job\n" {
		t.Fatalf("%+v", r)
	}
	if r := runProfile(t, "profile_ray.sh", stub, home, nil, []string{"missing.py"}); r.code != 2 || r.stdout != "" {
		t.Fatalf("missing script: %+v", r)
	}
}
