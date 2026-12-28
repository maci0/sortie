package cli

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestTableAlignsAndDropsEmptyColumns(t *testing.T) {
	tab := table{head: []string{"ID", "KEY", "SIZE", "STATE"}, right: []int{2}, state: []int{3}, optional: []int{1}}
	tab.add("é", "", "9 B", "running")
	tab.add("abc", "", "1.0 KiB", "")
	var out bytes.Buffer
	if err := tab.write(&out, false, 0); err != nil {
		t.Fatal(err)
	}
	if want := "ID      SIZE  STATE\né        9 B  running\nabc  1.0 KiB  -\n"; out.String() != want {
		t.Errorf("plain table:\n%q, want\n%q", &out, want)
	}
	out.Reset()
	if err := tab.write(&out, true, 0); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, styleGreen+"running"+styleReset+"\n") || !strings.Contains(text, styleBold+"ID"+styleReset+"   ") {
		t.Errorf("styled table: %q", text)
	}
	tab.rows[0][1] = "yes"
	tab.bare = true
	out.Reset()
	if err := tab.write(&out, false, 0); err != nil || !strings.HasPrefix(out.String(), "é    yes      9 B  running\n") {
		t.Errorf("bare table: %q, %v", &out, err)
	}
	tab.spare = []int{2, 1}
	for width, want := range map[int]string{26: "é    yes      9 B  running\n", 25: "é    yes  running\n", 5: "é    running\n"} {
		out.Reset()
		if err := tab.write(&out, false, width); err != nil || !strings.HasPrefix(out.String(), want) {
			t.Errorf("table at %d columns: %q, %v, want %q", width, &out, err, want)
		}
	}
}

func TestDisplaySizes(t *testing.T) {
	for n, want := range map[uint64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1<<20 - 1: "1.0 MiB", 1536 << 20: "1.5 GiB", 1<<64 - 1: "16.0 EiB",
	} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", n, got, want)
		}
	}
	for _, tc := range []struct {
		used, total uint64
		want        string
	}{{0, 0, "0.0/0.0 KiB"}, {51491648, 129476032, "49.1/123.5 GiB"}, {512, 4 << 20, "0.0/4.0 GiB"}} {
		if got := usedOf(tc.used, tc.total); got != tc.want {
			t.Errorf("usedOf(%d, %d) = %q, want %q", tc.used, tc.total, got, tc.want)
		}
	}
	for n, want := range map[uint64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestStateStyle(t *testing.T) {
	for state, want := range map[string]string{
		"running": styleGreen, "exited 0": styleGreen, "exited 3": styleRed, "FAIL": styleRed,
		"unknown (no route)": styleYellow, "disabled": "",
	} {
		if got := stateStyle(state); got != want {
			t.Errorf("stateStyle(%q) = %q, want %q", state, got, want)
		}
	}
}

func TestProfilesText(t *testing.T) {
	var out bytes.Buffer
	if err := (&App{Out: &out}).profiles(); err != nil {
		t.Fatal(err)
	}
	for _, name := range launchProfiles() {
		if profileHelp[name] == "" || !strings.Contains(out.String(), "\n"+name+" ") {
			t.Errorf("profiles lacks %s or its description:\n%s", name, &out)
		}
	}
	checkTextWidth(t, "profiles", out.String())
	if !strings.Contains(out.String(), "needs GH_RUNNER_URL and GH_RUNNER_TOKEN\n") || !strings.Contains(out.String(), "optional: GEEKBENCH_LICENSE_EMAIL with GEEKBENCH_KEY\n") {
		t.Errorf("profiles lacks environment keys:\n%s", &out)
	}
}

func TestWrapLines(t *testing.T) {
	long := "sortie: run needs a PROFILE or a path to your own script"
	for _, tc := range []struct {
		text  string
		width int
		want  string
	}{
		{"==> shell running in session 1 (log: sortie logs nw, attach: sortie attach nw)", 64, "==> shell running in session 1 (log: sortie logs nw,\n  attach: sortie attach nw)"},
		{"==> replica-3: using the server over ssh (session 20261228-120121)", 60, "==> replica-3: using the server over ssh\n  (session 20261228-120121)"},
		{"no session with that name, or its state is unknown (see sortie job ls)", 60, "no session with that name, or its state is unknown\n  (see sortie job ls)"},
		{long + "\n", 40, "sortie: run needs a PROFILE or a path to\n  your own script\n"},
		{long + "\n", 100, long + "\n"},
		{long + "\n", 39, long + "\n"}, // too narrow to help
		{"  " + long, 40, "  sortie: run needs a PROFILE or a path\n    to your own script"},
		{"\r" + long, 40, "\r" + long},
		{"é é é é é é é é é é é é é é é é é é é é", 40, "é é é é é é é é é é é é é é é é é é é é"},
		{"unknown --cloud tier (use all; see sortie gpus --help)", 48, "unknown --cloud tier (use all;\n  see sortie gpus --help)"},
		{"see https://example.com/a/very/long/address/that/does/not/fit now", 40, "see\n  https://example.com/a/very/long/address/that/does/not/fit\n  now"},
	} {
		if got := wrapLines(tc.text, tc.width); got != tc.want {
			t.Errorf("wrapLines(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
}

func TestTableWrapsLastColumn(t *testing.T) {
	tab := table{head: []string{"TARGET", "RESULT"}}
	tab.add("web-1", "the machine is not up yet, so nothing ran")
	for width, want := range map[int]string{
		0:  "TARGET  RESULT\nweb-1   the machine is not up yet, so nothing ran\n",
		36: "TARGET  RESULT\nweb-1   the machine is not up yet,\n        so nothing ran\n",
		20: "TARGET  RESULT\nweb-1   the machine is not up yet, so nothing ran\n", // too narrow to help
	} {
		var out bytes.Buffer
		if err := tab.write(&out, false, width); err != nil || out.String() != want {
			t.Errorf("at %d columns: %q, %v, want %q", width, &out, err, want)
		}
	}
}

func TestPrintRowKeepsColumns(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out}
	rows := table{head: []string{"ID", "EVENT"}, min: []int{5, 3}}
	for _, cells := range [][]string{{"a", "x"}, {"longer", "y"}, {"b", "a longer event"}} {
		if err := a.printRow(&rows, cells...); err != nil {
			t.Fatal(err)
		}
	}
	if want := "ID     EVENT\na      x\nlonger  y\nb      a longer event\n"; out.String() != want {
		t.Errorf("rows %q, want %q", &out, want)
	}
	// Which columns fit depends on min alone, not on the row.
	rows = table{head: []string{"ID", "KEY", "EVENT"}, min: []int{5, 5, 5}, spare: []int{1}, bare: true}
	for _, cell := range []string{"x", "a longer event"} {
		rows.rows = nil
		rows.add("a", "k", cell)
		out.Reset()
		if err := rows.write(&out, false, 19); err != nil || out.String() != "a      k      "+cell+"\n" {
			t.Errorf("row at 19 columns: %q, %v", &out, err)
		}
	}
}

func TestFitHelp(t *testing.T) {
	text := `Usage: sortie thing [OPTIONS] a very long usage line that wraps

Wait for the thing until it has ended, then say so.
A second sentence.

SECTION
  --flag=VALUE  a description that runs on
                over two lines
  --much-longer=VALUE
                short
  sortie thing --that is a long command to copy

Example: sortie thing --that is a long command to copy
`
	want := `Usage: sortie thing [OPTIONS] a very
       long usage line that wraps

Wait for the thing until it has ended,
then say so. A second sentence.

SECTION
  --flag=VALUE  a description that runs
                on over two lines
  --much-longer=VALUE
                short
  sortie thing --that is a long command to copy

Example: sortie thing --that is a long command to copy
`
	if got := fitHelp(text, 40); got != want {
		t.Errorf("fitHelp:\n%s\nwant\n%s", got, want)
	}
	if got := fitHelp(text, 100); got != text {
		t.Errorf("wide help changed:\n%s", got)
	}
	for cmd := range cmdUsage {
		if got := strings.Fields(fitHelp(cmdUsage[cmd], 80)); !slices.Equal(got, strings.Fields(cmdUsage[cmd])) {
			t.Errorf("%s: help lost or reordered words", cmd)
		}
	}
	for l := range strings.SplitSeq(fitHelp(usage, 80), "\n") {
		if len(l) > 80 {
			t.Errorf("wide line: %q", l)
		}
	}
}

func TestStepNamesTarget(t *testing.T) {
	var errOut bytes.Buffer
	a := &App{Err: &errOut}
	a.step("%[2]s %[1]s", "b", "a")
	a.target = "multi-1"
	a.step("%[2]s %[1]s", "b", "a")
	if want := "==> a b\n==> multi-1: a b\n"; errOut.String() != want {
		t.Errorf("steps %q, want %q", &errOut, want)
	}
}

func TestHintJoinsClosingParentheses(t *testing.T) {
	for msg, want := range map[string]string{
		"unknown flag -x":        "unknown flag -x (see sortie ls --help)",
		"unknown tier (use all)": "unknown tier (use all; see sortie ls --help)",
	} {
		if got := (hintError{errors.New(msg), "(see sortie ls --help)"}).Error(); got != want {
			t.Errorf("hint = %q, want %q", got, want)
		}
	}
}

func TestWrapUsage(t *testing.T) {
	const jobs = "Usage: sortie job run FILE | job ls | job logs [-f | --all] ID | job stop ID"
	for _, tc := range []struct {
		line  string
		width int
		want  string
	}{
		{jobs, 45, "Usage: sortie job run FILE | job ls |\n       job logs [-f | --all] ID | job stop ID"},
		{jobs, 80, jobs},
		{"Usage: sortie prune [--dry-run | --yes] [ID | --all [--old]] FILE", 45, "Usage: sortie prune [--dry-run | --yes]\n       [ID | --all [--old]] FILE"},
		{"Usage: sortie x [a very long group of words that never fits a line]", 40, "Usage: sortie x [a very long group of\n       words that never fits a line]"},
	} {
		if got := wrapUsage(tc.line, tc.width); got != tc.want {
			t.Errorf("wrapUsage(%q, %d) = %q, want %q", tc.line, tc.width, got, tc.want)
		}
	}
}

func TestStatsText(t *testing.T) {
	line := statsLine("1", [len(statKeys)]uint64{8, 40 << 20, 124 << 20, 4 << 30, 5 << 30, 61 << 20, 900})
	text := statsText(strings.TrimPrefix(line, "1"))
	if want := "CPU 8%, RAM 40.0/124.0 GiB, disk 4.0/5.0 TiB, RX 61.0 MiB, TX 900 B"; text != want {
		t.Errorf("statsText(%q) = %q, want %q", line, text, want)
	}
	want := "CPU 8%, RAM 40.0/124.0 GiB,\ndisk 4.0/5.0 TiB, RX 61.0 MiB,\nTX 900 B"
	if got := wrapTextAt(text, 0, 0, 34); got != want {
		t.Errorf("wrapped: %q, want %q", got, want)
	}
}

func TestOutcomeBlocks(t *testing.T) {
	results := []outcome{
		{Target: "web-1", ID: "1", Code: 1, Output: "worker exited; recent profile log: a b", text: "worker exited; recent profile log:\na\nb"},
		{Target: "web-2", ID: "2"},
	}
	want := "web-1  1  exit 1\n  worker exited; recent profile log:\n  a\n  b\n\nweb-2  2  exit 0\n\n"
	if got := outcomeBlocks(results, false, 80); got != want {
		t.Errorf("on a terminal: %q, want %q", got, want)
	}
	if got := outcomeBlocks(results, false, 0); got != "" {
		t.Errorf("redirected: %q, want the table", got)
	}
}
