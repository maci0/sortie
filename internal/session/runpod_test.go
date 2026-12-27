package session

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestRunPodSessionValidation(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	hk := testSSHPubKey(t)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	id := NewID(now)

	good := &Session{
		ID:          id,
		Backend:     "runpod",
		Agent:       "pod-abc123",
		Transport:   TransportSSH,
		Addr:        "213.192.6.97:40180",
		User:        "root",
		HostKey:     hk,
		GPU:         "NVIDIA GeForce RTX 4090",
		GPUCount:    2,
		Cloud:       "secure",
		CostPerHour: 0.88,
		Repo:        "o/repo",
		Workdir:     "~/.sortie/" + id + "/repo",
		Created:     now,
	}
	if err := st.Save(good); err != nil {
		t.Fatalf("Save valid runpod session: %v", err)
	}
	loaded, err := st.Load(good.ID)
	if err != nil {
		t.Fatalf("Load valid runpod session: %v", err)
	}
	if loaded.GPU != good.GPU || loaded.GPUCount != good.GPUCount || loaded.Cloud != good.Cloud ||
		loaded.CostPerHour != good.CostPerHour || loaded.HostKey != good.HostKey {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", loaded, good)
	}

	community := &Session{
		ID:        "20261227-100001",
		Backend:   "runpod",
		Transport: TransportSSH,
		Addr:      "10.0.0.5:22",
		Cloud:     "community",
	}
	if err := st.Save(community); err != nil {
		t.Fatalf("Save community runpod session: %v", err)
	}

	bad := []struct {
		name string
		s    Session
	}{
		{"runpod tailcat transport", Session{ID: "20261227-110000", Backend: "runpod", Transport: TransportTailcat, Addr: "tc12345678901234567890"}},
		{"runpod empty transport with addr", Session{ID: "20261227-110001", Backend: "runpod", Addr: "10.0.0.5:22"}},
		{"runpod wrong workdir", Session{ID: "20261227-110002", Backend: "runpod", Repo: "o/repo", Workdir: "/workspace"}},
		{"runpod negative gpu_count", Session{ID: "20261227-110003", Backend: "runpod", GPUCount: -1}},
		{"runpod negative cost", Session{ID: "20261227-110004", Backend: "runpod", CostPerHour: -0.01}},
		{"runpod NaN cost", Session{ID: "20261227-110005", Backend: "runpod", CostPerHour: math.NaN()}},
		{"runpod Inf cost", Session{ID: "20261227-110006", Backend: "runpod", CostPerHour: math.Inf(1)}},
		{"runpod bad cloud", Session{ID: "20261227-110007", Backend: "runpod", Cloud: "spot"}},
		{"runpod gpu control char", Session{ID: "20261227-110008", Backend: "runpod", GPU: "RTX\x1b[31m4090"}},
		{"runpod cloud control char", Session{ID: "20261227-110009", Backend: "runpod", Cloud: "secure\n"}},
		{"runpod gpu non-utf8", Session{ID: "20261227-110010", Backend: "runpod", GPU: "RTX\xff"}},
		{"gpu on ssh backend", Session{ID: "20261227-110011", Backend: "ssh", GPU: "NVIDIA GeForce RTX 4090"}},
		{"gpu_count on grok backend", Session{ID: "20261227-110012", Backend: "grok", GPUCount: 1}},
		{"cloud on provider backend", Session{ID: "20261227-110013", Backend: "provider", Provider: "foo", Cloud: "secure"}},
		{"runpod bad host_key", Session{ID: "20261227-110014", Backend: "runpod", Transport: TransportSSH, Addr: "10.0.0.5:22", HostKey: "not-a-key"}},
	}
	for _, tc := range bad {
		if err := st.Save(&tc.s); err == nil {
			t.Errorf("%s: Save accepted %+v", tc.name, tc.s)
		}
		if !strings.Contains(tc.name, "non-utf8") {
			if err := tc.s.validate(); err == nil {
				t.Errorf("%s: validate accepted %+v", tc.name, tc.s)
			}
		}
	}
}
