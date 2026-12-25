package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

var inventoryFields = []schemaField{
	optStr("os"), optStr("arch"),
	{Name: "logical_cpus", Type: "integer", Nullable: true},
	{Name: "memory_total_kib", Type: "integer", Nullable: true},
	{Name: "disk_total_kib", Type: "integer", Nullable: true},
}

type inventory struct {
	OS             *string `json:"os"`
	Arch           *string `json:"arch"`
	LogicalCPUs    *uint64 `json:"logical_cpus"`
	MemoryTotalKiB *uint64 `json:"memory_total_kib"`
	DiskTotalKiB   *uint64 `json:"disk_total_kib"`
}

const inventoryCommand = `LC_ALL=C; export LC_ALL
os=$(uname -s 2>/dev/null)
case "$os" in
    Linux) memory=$(awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo 2>/dev/null) ;;
    Darwin) memory=$(sysctl -n hw.memsize 2>/dev/null | awk '/^[0-9]+$/ {printf "%.0f", $1/1024}') ;;
esac
printf '%s\n' "$os" "$(uname -m 2>/dev/null)" "$(getconf _NPROCESSORS_ONLN 2>/dev/null)" "$memory" "$(df -Pk / 2>/dev/null | awk 'NR==2 {print $2}')"
printf '%s\n' end`

func inspectInventoryOn(ctx context.Context, v *vm.VM) inventory {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	raw, err := v.OutputCtx(ctx, inventoryCommand)
	if err != nil {
		return inventory{}
	}
	return parseInventory(raw)
}

func inspectInventory(ctx context.Context, s *session.Session) inventory {
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	v, err := vm.Probe(ctx, connOf(s))
	if err != nil {
		return inventory{}
	}
	defer v.Close()
	return inspectInventoryOn(ctx, v)
}

func parseInventory(raw string) inventory {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	fields := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if len(fields) != 6 || fields[5] != "end" {
		return inventory{}
	}
	label := func(s string) *string {
		return optional(textbound.SingleLine(textbound.TruncateBytes([]byte(s), 64)))
	}
	number := func(s string) *uint64 {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || n == 0 {
			return nil
		}
		return &n
	}
	return inventory{label(fields[0]), label(fields[1]), number(fields[2]), number(fields[3]), number(fields[4])}
}

func (i inventory) print(out io.Writer) {
	label := func(p *string) string {
		if p == nil {
			return "unknown"
		}
		return *p
	}
	number := func(p *uint64, unit string) string {
		if p == nil {
			return "unknown"
		}
		return strconv.FormatUint(*p, 10) + unit
	}
	fmt.Fprintf(out, "os       %s\narch     %s\ncpus     %s\nmemory   %s\ndisk     %s\n",
		label(i.OS), label(i.Arch), number(i.LogicalCPUs, ""), number(i.MemoryTotalKiB, " KiB"), number(i.DiskTotalKiB, " KiB"))
}
