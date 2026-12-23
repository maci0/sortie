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

// postgresStubs stand in for initdb and postgres. Like the real one, initdb takes only an absent or empty
// directory, writes PG_VERSION first and removes its files when it fails. INITDB picks its end: crash
// kills the profile with it, killed only initdb, fail exits 1. postgres needs a finished cluster.
func postgresStubs(t *testing.T) string {
	t.Helper()
	return bashStubDir(t, map[string]string{
		"initdb": `if [[ -n $(ls -A "$2/" 2>/dev/null) ]]; then echo "initdb: not empty" >&2; exit 1; fi
mkdir -p "$2"
echo 16 > "$2/PG_VERSION"
case ${INITDB:-} in
  crash) kill -KILL $PPID $$ ;;
  killed) kill -KILL $$ ;;
  fail) rm "$2/PG_VERSION"; exit 1 ;;
esac
echo "$PPID" > "$2/pg_control"`,
		"postgres": `[[ -s $2/PG_VERSION && -s $2/pg_control ]] || exit 8
: > "$2/postmaster.opts"
cat "$2/pg_control"`,
	})
}

// A machine that dies during initdb leaves PG_VERSION without a usable cluster. The next start must
// initialize again, in the directory itself: it can be a symlink or a mount point, which no rename replaces.
func TestPostgresProfileRetriesKilledInit(t *testing.T) {
	machineOnly(t)
	stub := postgresStubs(t)
	for _, layout := range []string{"absent", "empty", "symlink"} {
		for _, end := range []string{"crash", "killed", "fail"} {
			t.Run(layout+"/"+end, func(t *testing.T) {
				home := t.TempDir()
				data := filepath.Join(home, ".sortie", "sess1", "postgres-data")
				disk := data
				if layout == "symlink" {
					disk = filepath.Join(home, "disk")
				}
				if err := os.MkdirAll(filepath.Dir(data), 0o700); err != nil {
					t.Fatal(err)
				}
				if layout != "absent" {
					if err := os.Mkdir(disk, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if layout == "symlink" {
					if err := os.Symlink(disk, data); err != nil {
						t.Fatal(err)
					}
				}
				before, _ := os.Stat(disk)
				if r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x", "INITDB=" + end}, nil); r.code == 0 {
					t.Fatalf("%s init succeeded: %+v", end, r)
				}
				first := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x"}, nil)
				if first.code != 0 || first.stdout == "" {
					t.Fatalf("start after a %s init: %+v", end, first)
				}
				if again := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x"}, nil); again.code != 0 || again.stdout != first.stdout {
					t.Errorf("restart: %+v, want the cluster %q", again, first.stdout)
				}
				if after, err := os.Stat(disk); err != nil || before != nil && !os.SameFile(before, after) {
					t.Errorf("the prepared directory was replaced: %v", err)
				}
				if _, err := os.Stat(filepath.Join(disk, "pg_control")); err != nil {
					t.Errorf("the cluster is not in the prepared directory: %v", err)
				}
			})
		}
	}
}

// Only what an interrupted initdb left may be cleared. A finished cluster, files that were there before
// and a cluster put in place after a failed init all survive every later start.
func TestPostgresProfileKeepsExistingData(t *testing.T) {
	machineOnly(t)
	stub := postgresStubs(t)
	cluster := map[string]string{"PG_VERSION": "16\n", "pg_control": "mine\n", ".hidden": "x\n"}
	used := map[string]string{"PG_VERSION": "16\n", "pg_control": "mine\n", "postmaster.opts": ""}
	for _, tc := range []struct {
		name       string
		failFirst  bool // a start whose initdb fails comes before the files
		staleMark  bool // the marker is there although the cluster has been in use
		files      map[string]string
		wantStarts bool
	}{
		{name: "finished cluster", files: cluster, wantStarts: true},
		{name: "used cluster with a marker", files: used, staleMark: true, wantStarts: true},
		{name: "cluster restored after a failed init", files: cluster, failFirst: true, wantStarts: true},
		{name: "foreign files", files: map[string]string{"notes": "x\n", ".hidden": "x\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			data := filepath.Join(home, ".sortie", "sess1", "postgres-data")
			if tc.failFirst {
				if r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x", "INITDB=fail"}, nil); r.code != 1 {
					t.Fatalf("failed init: %+v", r)
				}
			}
			if err := os.MkdirAll(data, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(data, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.staleMark {
				if err := os.WriteFile(data+".initializing", nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for i := range 2 {
				r := runProfile(t, "profile_postgres.sh", stub, home, []string{"POSTGRES_PASSWORD=x"}, nil)
				if tc.wantStarts && (r.code != 0 || r.stdout != "mine\n") || !tc.wantStarts && r.code == 0 {
					t.Errorf("start %d: %+v, want started = %v", i, r, tc.wantStarts)
				}
				for name, body := range tc.files {
					if b, err := os.ReadFile(filepath.Join(data, name)); err != nil || string(b) != body {
						t.Errorf("start %d: %s = %q, %v, want %q", i, name, b, err, body)
					}
				}
			}
		})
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
