package session

import "testing"

func TestValidHostKeyEdgeCases(t *testing.T) {
	hk := testSSHPubKey(t)
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"canonical", hk, true},
		{"empty", "", false},
		{"no space", "ssh-ed25519", false},
		{"leading space", " " + hk, false},
		{"trailing space", hk + " ", false},
		{"double space", "ssh-ed25519  AAAA", false},
		{"comment", hk + " user@host", false},
		{"options", "no-port-forwarding " + hk, false},
		{"newline", hk + "\n", false},
		{"control", hk + "\x00", false},
		{"empty type", " AAAA", false},
		{"empty key", "ssh-ed25519 ", false},
		{"only space", " ", false},
	}
	for _, tc := range cases {
		if got := ValidHostKey(tc.line); got != tc.want {
			t.Errorf("%s: ValidHostKey(%q) = %v, want %v", tc.name, tc.line, got, tc.want)
		}
	}
}
