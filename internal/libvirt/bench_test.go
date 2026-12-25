package libvirt

import (
	"fmt"
	"net/netip"
	"testing"
	"time"
)

func benchDomains(n int) []Domain {
	now := time.Unix(1700000000, 0)
	v4 := netip.MustParsePrefix("10.0.0.2/24")
	v6 := netip.MustParsePrefix("fd00::2/64")
	out := make([]Domain, n)
	for i := range n {
		var id UUID
		id[0] = byte(i >> 8)
		id[1] = byte(i)
		id[15] = 1
		out[i] = Domain{
			Name:        fmt.Sprintf("worker-%04d", i),
			UUID:        id,
			Title:       "Worker node & <test>",
			Description: "sortie session \"prod\" 'alpha'",
			State:       Running,
			Arch:        "x86_64",
			CPUs:        8,
			CPUModel:    "host-passthrough",
			MemoryKiB:   16 << 20,
			OS:          "http://ubuntu.com/ubuntu/24.04",
			DiskKiB:     100 << 20,
			DiskDevice:  "/dev/vda1",
			DiskFormat:  "raw",
			NIC:         "eth0",
			MAC:         "52:54:00:12:34:56",
			IPv4:        v4,
			IPv6:        v6,
			VNC:         5901,
			DiskUsedKiB: 20 << 20,
			Sample: Sample{
				At:         now,
				UsedKiB:    4 << 20,
				CPUTime:    120 * time.Second,
				RxBytes:    1 << 30,
				TxBytes:    512 << 20,
				ReadBytes:  2 << 30,
				WriteBytes: 1 << 30,
			},
		}
	}
	return out
}

func BenchmarkDomainXML(b *testing.B) {
	dom := benchDomains(1)[0]
	b.ReportAllocs()
	for b.Loop() {
		if _, err := domainDesc(dom, 42); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNetworkXML(b *testing.B) {
	dom := benchDomains(1)[0]
	b.ReportAllocs()
	for b.Loop() {
		if _, err := networkDesc(dom); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPoolXML(b *testing.B) {
	dom := benchDomains(1)[0]
	b.ReportAllocs()
	for b.Loop() {
		_ = poolDesc(dom)
	}
}

func BenchmarkVolXML(b *testing.B) {
	dom := benchDomains(1)[0]
	b.ReportAllocs()
	for b.Loop() {
		_ = volDesc(dom)
	}
}

func BenchmarkAllStats100(b *testing.B)  { benchAllStats(b, 100) }
func BenchmarkAllStats1000(b *testing.B) { benchAllStats(b, 1000) }

func benchAllStats(b *testing.B, n int) {
	var s Server
	s.Update(benchDomains(n))
	// XDR args: count=0 domains, stats=0, flags=0.
	var args encoder
	args.u32(0)
	args.u32(0)
	args.u32(0)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		d := &decoder{b: args.b}
		var e encoder
		if err := s.allStats(d, &e); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDomainXML1000(b *testing.B) {
	doms := benchDomains(1000)
	b.ReportAllocs()
	for b.Loop() {
		for i := range doms {
			if _, err := domainDesc(doms[i], int32(i+1)); err != nil {
				b.Fatal(err)
			}
		}
	}
}
