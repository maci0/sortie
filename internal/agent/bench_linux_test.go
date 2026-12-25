//go:build linux

package agent

import "testing"

const (
	benchProcStat = `cpu  123456 789 45678 9876543 1234 0 567 89 0 0
cpu0 30864 197 11419 2469135 308 0 141 22 0 0
cpu1 30864 197 11419 2469135 308 0 141 22 0 0
cpu2 30864 197 11419 2469135 308 0 141 22 0 0
cpu3 30864 197 11419 2469135 308 0 141 22 0 0
intr 12345678 0 0 0 0 0 0 0 0 0 0
ctxt 98765432
btime 1700000000
processes 12345
procs_running 2
procs_blocked 0
softirq 54321 0 1234 0 0 0 0 0 0 0 0
`

	benchProcNetTCP = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:2808 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1001 1 0 100 0 0 10 0
   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1002 1 0 100 0 0 10 0
   2: 0100007F:170D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1003 1 0 100 0 0 10 0
   3: 0100007F:9999 0100007F:2808 01 00000000:00000000 00:00000000 00000000  1000        0 1004 1 0 100 0 0 10 0
   4: 00000000:1226 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1005 1 0 100 0 0 10 0
`
)

func BenchmarkParseCPUStats(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := parseCPUStats(benchProcStat); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadProcStat(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := readCPUStats(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadMeminfo(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := readMeminfo(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReadNetDev(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		rx, tx := readNetDev()
		_ = rx + tx
	}
}

func BenchmarkScanTCPListenersText(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		scanTCPListenersText(benchProcNetTCP, false, func(isV6 bool, host, portHex string, fields []string) bool {
			return false
		})
	}
}

func BenchmarkHandleMachine(b *testing.B) {
	// Warm one-time caches (arch, clock ticks).
	if _, err := handleMachine(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := handleMachine(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}
