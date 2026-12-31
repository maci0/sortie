package backend

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// fakeAWS keeps one security group and one instance as files in $AWS_STATE. FAIL names a call that
// fails. The instance starts without an address, and its group stays in use for one call after
// termination, as on EC2.
const fakeAWS = `cd "$AWS_STATE" || exit 9
while [[ $1 == --* ]]; do shift 2; done
echo "$*" >>calls
if [[ -n ${FAIL:-} && "$1 $2" == *"$FAIL" ]]; then echo "An error occurred (UnauthorizedOperation)" >&2; exit 254; fi
instance() { jq -c --arg state "$(<state)" '{Reservations: [{Instances: [{InstanceId: "i-1", State: {Name: $state},
  StateReason: {Message: "Server.InsufficientInstanceCapacity"}, Tags: .TagSpecifications[0].Tags}
  + (if $state == "running" then {PublicIpAddress: "198.51.100.20"} else {} end)]}]}' run.json; }
case "$1 $2" in
  "sts get-caller-identity") echo '{}' ;;
  "ssm get-parameter") echo '{"Parameter":{"Value":"ami-1"}}' ;;
  "ec2 describe-vpcs") if [[ -n ${SUBNETS:-} ]]; then echo '{"Vpcs":[]}'; else echo '{"Vpcs":[{"VpcId":"vpc-default"}]}'; fi ;;
  "ec2 describe-subnets")
    if [[ $3 == --subnet-ids ]]; then echo "{\"Subnets\":[{\"SubnetId\":\"$4\",\"VpcId\":\"vpc-named\"}]}"; else echo "{\"Subnets\":$SUBNETS}"; fi ;;
  "ec2 describe-instance-types") echo '{"InstanceTypes":[{"ProcessorInfo":{"SupportedArchitectures":["arm64"]}}]}' ;;
  "ec2 create-security-group") echo sg-1 >group; echo '{"GroupId":"sg-1"}' ;;
  "ec2 describe-security-groups") if [[ -e group ]]; then echo '{"SecurityGroups":[{"GroupId":"sg-1"}]}'; else echo '{"SecurityGroups":[]}'; fi ;;
  "ec2 authorize-security-group-ingress") ;;
  "ec2 run-instances") cp "${4#file://}" run.json; echo "${SPAWN:-pending}" >state; if [[ -n ${LOST:-} ]]; then echo "An error occurred (IdempotentParameterMismatch)" >&2; exit 254; fi ;;
  "ec2 describe-instances")
    if [[ -e state && $* == *"$(<state)"* ]]; then instance; else echo '{"Reservations":[]}'; fi
    if [[ -e state && $(<state) == pending ]]; then echo running >state; fi ;;
  "ec2 terminate-instances") echo shutting-down >state ;;
  "ec2 delete-security-group")
    if [[ -e state && $(<state) != terminated ]]; then echo terminated >state; echo "An error occurred (DependencyViolation)" >&2; exit 254; fi
    rm group ;;
  *) echo "unexpected: $*" >&2; exit 9 ;;
esac
`

// installEC2Provider puts the shipped script on PATH under its installed name, with a fake AWS CLI.
func installEC2Provider(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the provider is a bash script")
	}
	for _, tool := range []string{"bash", "jq", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not on PATH")
		}
	}
	if out, err := exec.Command("bash", "-c", `((BASH_VERSINFO[0] >= 5))`).CombinedOutput(); err != nil {
		t.Skipf("bash is older than 5: %s", out)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-provider-ec2.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin, state := t.TempDir(), t.TempDir()
	if err := os.Symlink(script, filepath.Join(bin, ProviderBinary("ec2"))); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"aws": fakeAWS, "curl": "echo 192.0.2.7\n", "sleep": "exit 0\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AWS_STATE", state)
	return state
}

func ec2Backend(t *testing.T, options ...string) Backend {
	t.Helper()
	parsed, err := ParseProviderOpts(options)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeProviderOpts(parsed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New("provider", map[string]string{"provider": "ec2", "provider_opts": encoded})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readState(t *testing.T, state, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(state, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEC2ProviderLifecycle(t *testing.T) {
	state := installEC2Provider(t)
	b := ec2Backend(t, "instance-type=t4g.micro", "market=spot", "max-lifetime=2h", "udp-port=41000")
	s := &session.Session{ID: "20261225-040000", Backend: "provider"}
	env := Env{PubKey: genTestPubKey(t)}
	if err := b.Provision(t.Context(), s, env); err != nil {
		t.Fatal(err)
	}
	if s.Agent != "us-east-1:20261225-040000" || s.Addr != "198.51.100.20:22" || s.User != "ubuntu" || !strings.HasPrefix(s.HostKey, "ssh-ed25519 ") {
		t.Fatalf("session: %+v", s)
	}
	var run struct {
		ClientToken, UserData, InstanceInitiatedShutdownBehavior string
		CreditSpecification                                      struct{ CpuCredits string }
		InstanceMarketOptions                                    struct{ MarketType string }
		MetadataOptions                                          struct{ HttpTokens string }
	}
	if err := json.Unmarshal([]byte(readState(t, state, "run.json")), &run); err != nil {
		t.Fatal(err)
	}
	if run.ClientToken != s.ID || run.InstanceInitiatedShutdownBehavior != "terminate" || run.CreditSpecification.CpuCredits != "standard" ||
		run.InstanceMarketOptions.MarketType != "spot" || run.MetadataOptions.HttpTokens != "required" {
		t.Errorf("run-instances request: %+v", run)
	}
	for _, want := range []string{"#cloud-config\n", env.PubKey, "OnCalendar=20", "sortie-lifetime.timer"} {
		if !strings.Contains(run.UserData, want) {
			t.Errorf("user data lacks %q", want)
		}
	}
	calls := readState(t, state, "calls")
	if !strings.Contains(calls, `"CidrIp":"192.0.2.7/32"`) || !strings.Contains(calls, `"FromPort":41000`) || strings.Contains(calls, "PRIVATE KEY") {
		t.Errorf("calls:\n%s", calls)
	}

	// A launch that lost its answer finds the same machine and host key.
	again := &session.Session{ID: s.ID, Backend: "provider"}
	if err := b.Provision(t.Context(), again, env); err != nil {
		t.Fatal(err)
	}
	if again.Addr != s.Addr || again.HostKey != s.HostKey || strings.Count(readState(t, state, "calls"), "run-instances") != 1 {
		t.Errorf("repeated launch: %+v", again)
	}
	if got := b.Status(t.Context(), s); got != Running {
		t.Errorf("status = %s", got)
	}
	for range 2 {
		if err := b.Release(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(state, "group")); !os.IsNotExist(err) {
		t.Errorf("security group left behind: %v", err)
	}
	if got := b.Status(t.Context(), s); got != Stopped {
		t.Errorf("status after release = %s", got)
	}
}

func TestEC2ProviderFailures(t *testing.T) {
	for _, tc := range []struct {
		name, env, want string
		options         []string
		handle          bool // reported, so sortie can release what exists
	}{
		{"no credentials", "FAIL=get-caller-identity", "no working credentials", nil, false},
		{"unknown option", "", "unknown or repeated --provider-opt=size", []string{"size=large"}, false},
		{"bad port", "", "bad --provider-opt=udp-port", []string{"udp-port=70000"}, false},
		{"short life", "", "max-lifetime must be 10m to 30d", []string{"max-lifetime=1m"}, false},
		{"bad subnet", "", "bad --provider-opt=subnet", []string{"subnet=vpc-1"}, false},
		{"no public subnet", "SUBNETS=[" + privateSubnet + "]", "no subnet that assigns public addresses", nil, true},
		{"several public subnets", "SUBNETS=[" + publicSubnet + "," + strings.ReplaceAll(publicSubnet, "0a", "0b") + "]", "one of: subnet-0a0a0a0a subnet-0b0b0b0b", nil, true},
		{"run refused", "FAIL=run-instances", "UnauthorizedOperation", nil, true},
		{"no capacity", "SPAWN=terminated", "InsufficientInstanceCapacity", []string{"market=spot"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := installEC2Provider(t)
			if key, value, ok := strings.Cut(tc.env, "="); ok {
				t.Setenv(key, value)
			}
			b := ec2Backend(t, tc.options...)
			s := &session.Session{ID: "20261225-040000", Backend: "provider"}
			err := b.Provision(t.Context(), s, Env{PubKey: genTestPubKey(t)})
			if err == nil || !strings.Contains(err.Error(), tc.want) || (s.Agent != "") != tc.handle {
				t.Fatalf("got %v with handle %q, want %q", err, s.Agent, tc.want)
			}
			t.Setenv("FAIL", "")
			if err := b.Release(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(state, "group")); !os.IsNotExist(err) {
				t.Errorf("security group left behind: %v", err)
			}
		})
	}
}

const (
	publicSubnet  = `{"SubnetId":"subnet-0a0a0a0a","VpcId":"vpc-1","State":"available","MapPublicIpOnLaunch":true}`
	privateSubnet = `{"SubnetId":"subnet-0c0c0c0c","VpcId":"vpc-1","State":"available","MapPublicIpOnLaunch":false}`
)

func TestEC2ProviderSubnet(t *testing.T) {
	for _, tc := range []struct {
		name, subnets, subnet, vpc string
		options                    []string
	}{
		{"default VPC", "", "", "", nil},
		{"only public subnet", "[" + privateSubnet + "," + publicSubnet + "]", "subnet-0a0a0a0a", "vpc-1", nil},
		{"named", "[" + publicSubnet + "]", "subnet-0d0d0d0d", "vpc-named", []string{"subnet=subnet-0d0d0d0d"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := installEC2Provider(t)
			t.Setenv("SUBNETS", tc.subnets)
			s := &session.Session{ID: "20261225-040000", Backend: "provider"}
			if err := ec2Backend(t, tc.options...).Provision(t.Context(), s, Env{PubKey: genTestPubKey(t)}); err != nil {
				t.Fatal(err)
			}
			var run struct {
				NetworkInterfaces []struct {
					SubnetId                 string
					AssociatePublicIpAddress bool
				}
			}
			if err := json.Unmarshal([]byte(readState(t, state, "run.json")), &run); err != nil {
				t.Fatal(err)
			}
			if len(run.NetworkInterfaces) != 1 || run.NetworkInterfaces[0].SubnetId != tc.subnet || !run.NetworkInterfaces[0].AssociatePublicIpAddress {
				t.Errorf("interfaces: %+v", run.NetworkInterfaces)
			}
			want := "create-security-group --group-name"
			if tc.vpc != "" {
				want = "create-security-group --vpc-id " + tc.vpc + " --group-name"
			}
			if calls := readState(t, state, "calls"); !strings.Contains(calls, want) {
				t.Errorf("no %q in calls:\n%s", want, calls)
			}
		})
	}
}

// EC2 rejects a repeated token with new user data when the first call did create the instance.
func TestEC2ProviderAdoptsLostInstance(t *testing.T) {
	installEC2Provider(t)
	t.Setenv("LOST", "1")
	s := &session.Session{ID: "20261225-040000", Backend: "provider"}
	if err := ec2Backend(t).Provision(t.Context(), s, Env{PubKey: genTestPubKey(t)}); err != nil || s.Addr == "" {
		t.Fatalf("%v: %+v", err, s)
	}
}

func TestEC2ProviderHandle(t *testing.T) {
	installEC2Provider(t)
	b := ec2Backend(t)
	for _, handle := range []string{"i-123", "us-east-1:", "us-east-1:a$b", "US:a"} {
		if err := b.Release(t.Context(), &session.Session{Agent: handle}); err == nil || !strings.Contains(err.Error(), "bad handle") {
			t.Errorf("%q: %v", handle, err)
		}
	}
}
