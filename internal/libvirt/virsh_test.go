package libvirt

import (
	"net/netip"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestVirshMonitoring(t *testing.T) {
	virsh, err := exec.LookPath("virsh")
	if err != nil {
		t.Skip("virsh unavailable")
	}
	d := worker(Running)
	d.Session = SessionInfo{ID: "demo", Backend: "runpod", GPU: "A&B"}
	d.NIC, d.MAC, d.IPv4 = "eth0", "52:54:00:00:00:01", netip.MustParsePrefix("10.0.0.2/24")
	d.NICLink, d.NICMTU = "down", 1500
	d.TailscaleIPv4 = netip.MustParsePrefix("100.64.1.2/32")
	d.DiskDevice, d.DiskKiB, d.DiskUsedKiB = "/dev/vda", 100, 10
	d.Sample = Sample{At: time.Now(), GuestTime: time.Unix(1700000000, 0), Zone: "UTC", Load: &[3]float64{1, 2, 3}, UsedKiB: 2048,
		CPUTime: time.Second, CPU: &CPUStats{User: 900000000, System: 100000000}, VCPU: &[]uint64{100000000, 200000000, 300000000, 400000000},
		Memory: &MemoryStats{Free: 512, Cached: 1000}, IO: &IOStats{Reads: 23, Writes: 42},
		Interfaces: &[]InterfaceSample{{Name: "eth0", Rx: [4]uint64{1000, 2}}, {Name: "tailscale0", Rx: [4]uint64{999, 3}}}}
	s := &Server{Hostname: "sortie", Now: func() time.Time { return d.Sample.At }}
	s.Update([]Domain{d})
	c := serve(t, s)
	uri := "qemu+unix:///system?socket=" + c.conn.RemoteAddr().String()
	for _, tt := range [][2]string{
		{"domstats worker --interface", "net.1.rx.bytes=999"},
		{"domstats worker --block", "block.0.rd.reqs=23"},
		{"dommemstat worker", "disk_caches 1000"},
		{"domifstat worker tailscale0", "999"},
		{"domif-getlink worker eth0", "down"},
		{"domblkstat worker vda", "23"},
		{"cpu-stats worker", "0.900"},
		{"vcpuinfo worker", "0.4"},
		{"nodecpumap", "yyyy"},
		{"nodememstats", "512"},
		{"nodecpustats", "900000000"},
		{"freecell", "2048"},
		{"freecell --all", "2048"},
		{"domtime worker", "1700000000"},
		{"guestinfo worker", "timezone.name"},
		{"net-dhcp-leases worker", "100.64.1.2"},
		{"metadata worker urn:sortie:session:1", "A&amp;B"},
		{"dumpxml worker --inactive", "urn:sortie:session:1"},
	} {
		cmd := exec.CommandContext(t.Context(), virsh, "-c", uri, tt[0])
		cmd.Env = append(cmd.Environ(), "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), tt[1]) {
			t.Errorf("%s: %v, want %q in %s", tt[0], err, tt[1], out)
		}
	}
}
