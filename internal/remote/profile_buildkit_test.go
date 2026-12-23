package remote

import (
	"strings"
	"testing"
)

func TestBuildKitProfileUsesLocalDaemonlessContainer(t *testing.T) {
	stub := stubDir(t, map[string]string{
		"sudo": `[ "$1" = -n ] || exit 99
shift
export VIA_SUDO=1
exec "$@"`,
		"docker": `[ "${DOCKER_CONTEXT+x}" = '' ] || exit 99
[ "$1 $2" = '--host unix:///var/run/docker.sock' ] || exit 99
shift 2
[ "${NEED_SUDO:-}" = "${VIA_SUDO:-}" ] || exit 1
[ "$1" != info ] || exit 0
[ "$1 $2 $3 $5 $6" = 'run --rm --name --privileged --volume' ] || exit 99
[ "$7" = "$PWD:/workspace" ] || exit 99
shift 7
[ "$#" -eq 8 ] && [ "$8" = 'context=some path' ] || exit 99
[ "$*" = '--workdir /workspace --entrypoint buildctl-daemonless.sh moby/buildkit:buildx-stable-1 build --local context=some path' ] || exit 99
echo 'build ran'
exit 7`,
	})
	env := []string{"DOCKER_CONTEXT=elsewhere", "DOCKER_HOST=tcp://remote:2375"}
	for _, needSudo := range []string{"NEED_SUDO=", "NEED_SUDO=1"} {
		r := runProfile(t, "profile_buildkit.sh", stub, t.TempDir(), append(env, needSudo), []string{"--local", "context=some path"})
		if r.code != 7 || !strings.Contains(r.stdout, "build ran") {
			t.Fatalf("buildkit profile with %s: %+v", needSudo, r)
		}
	}
	r := runProfile(t, "profile_buildkit.sh", stub, t.TempDir(), nil, nil)
	if r.code != 2 || !strings.Contains(r.stderr, "usage:") {
		t.Fatalf("missing flags: %+v", r)
	}
}
