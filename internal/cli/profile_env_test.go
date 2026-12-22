package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

// A profile's required and paired env keys are checked here, before any machine starts; the
// script's own check only runs on the machine, after provisioning.
func TestReadProfileChecksProfileEnv(t *testing.T) {
	t.Setenv("SORTIE_NOMAD_MODE", "external")
	for _, tc := range []struct {
		profile string
		env     string
		want    string
	}{
		{remote.ProfileK0s, "K0S_TOKEN=t\n", ""},
		{remote.ProfileK0s, "", "needs K0S_TOKEN"},
		{remote.ProfileK0s, "# k0s.env\nNODE_IP=10.0.0.2\n", "needs K0S_TOKEN"},
		{remote.ProfileK0s, "K0S_TOKEN=\n", "needs K0S_TOKEN"},
		{remote.ProfileK0s, "K0S_TOKEN=\nK0S_TOKEN=t\n", ""}, // last assignment wins, as on the machine
		{remote.ProfileNomad, "NOMAD_SERVERS=10.0.0.1:4647\n", ""},
		{remote.ProfileNomad, "NOMAD_DATACENTER=dc1\n", "needs NOMAD_SERVERS"},
		{remote.ProfileGHRunner, "GH_RUNNER_URL=https://github.com/o/r\nGH_RUNNER_TOKEN=t\n", ""},
		{remote.ProfileGHRunner, "GH_RUNNER_URL=https://github.com/o/r\n", "needs GH_RUNNER_TOKEN"},
		{remote.ProfileBench, "", ""},
		{remote.ProfileBench, "GEEKBENCH=6\n", ""},
		{remote.ProfileBench, "GEEKBENCH_LICENSE_EMAIL=a@b\nGEEKBENCH_KEY=secret-value\n", ""},
		{remote.ProfileBench, "GEEKBENCH_KEY=secret-value\n", "both GEEKBENCH_LICENSE_EMAIL and GEEKBENCH_KEY"},
		{remote.ProfileGeekbench, "GEEKBENCH_LICENSE_EMAIL=a@b\n", "both GEEKBENCH_LICENSE_EMAIL and GEEKBENCH_KEY"},
		{remote.ProfileCustom, "A=1\n", ""},
	} {
		dir := t.TempDir()
		flags := runFlags{profile: tc.profile}
		if tc.profile == remote.ProfileCustom {
			script := filepath.Join(dir, "p.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			flags.profileFile = script
		}
		if tc.env != "" {
			env := filepath.Join(dir, "env")
			if err := os.WriteFile(env, []byte(tc.env), 0o600); err != nil {
				t.Fatal(err)
			}
			flags.envFile = env
		}
		err := (&launch{flags: flags}).readProfile()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s with env file %q: %v", tc.profile, tc.env, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s with env file %q = %v, want an error with %q", tc.profile, tc.env, err, tc.want)
		case err != nil && strings.Contains(err.Error(), "secret-value"):
			t.Errorf("%s: error leaks a value: %v", tc.profile, err)
		}
	}
}

// TestEnvValuesLastWins checks env-file reads match launch.sh exports: a repeated key keeps the
// last assignment, so the check and the machine agree on the value.
func TestEnvValuesLastWins(t *testing.T) {
	got, err := parseEnvFile([]byte("# c\nA=1\nB=\nA=2\n"))
	if err != nil {
		t.Fatalf("parseEnvFile: %v", err)
	}
	if got["A"] != "2" || got["B"] != "" || len(got) != 2 {
		t.Errorf("parseEnvFile = %q, want A=2, B empty", got)
	}
	if got, err := parseEnvFile(nil); err != nil || len(got) != 0 {
		t.Errorf("parseEnvFile(nil) = %q, %v; want empty", got, err)
	}
}

// profileEnvs mirrors each script's own env contract, and a key renamed
// in one without the other would let a launch provision a machine that then exits 2.
func TestProfileEnvMatchesScript(t *testing.T) {
	for profile, want := range profileEnvs {
		script, ok := remote.ProfileScript(profile)
		if !ok {
			t.Fatalf("%s has no script", profile)
		}
		for _, key := range append(append([]string(nil), want.required...), want.paired...) {
			if !bytes.Contains(script, []byte(key)) {
				t.Errorf("%s script does not read %s", profile, key)
			}
		}
	}
}
