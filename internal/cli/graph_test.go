package cli

import (
	"runtime"
	"slices"
	"testing"
)

func TestGraph(t *testing.T) {
	for _, tc := range []struct {
		percents      []int
		width, height int
		want          []string
	}{
		{nil, 3, 1, []string{"   "}},
		{[]int{0, 1, 50, 100}, 6, 1, []string{"  ▁▁▄▇"}},
		{[]int{0, 1, 50, 100}, 2, 1, []string{"▄▇"}},
		{[]int{0, 50, -1, 75, 100}, 5, 2, []string{"   ▄█", "▁█ ██"}},
	} {
		if got := graph(tc.percents, tc.width, tc.height); !slices.Equal(got, tc.want) {
			t.Errorf("graph(%v, %d, %d) = %q, want %q", tc.percents, tc.width, tc.height, got, tc.want)
		}
	}
}

func TestMeterColors(t *testing.T) {
	for percent, want := range map[int]string{
		0:   styleDim + "──────────" + styleReset,
		50:  styleCyan + "━━━━━" + styleReset + styleDim + "─────" + styleReset,
		84:  styleCyan + "━━━━━━━━" + styleReset + styleDim + "──" + styleReset,
		85:  styleYellow + "━━━━━━━━━" + styleReset + styleDim + "─" + styleReset,
		95:  styleRed + "━━━━━━━━━━" + styleReset,
		100: styleRed + "━━━━━━━━━━" + styleReset,
	} {
		if got := paintGraph(meter(percent)); got != want {
			t.Errorf("meter at %d%%: %q, want %q", percent, got, want)
		}
	}
	if got, want := paintGraph(" ▁█"), styleCyan+" ▁█"+styleReset; got != want {
		t.Errorf("graph: %q, want %q", got, want)
	}
}

func TestPercentOf(t *testing.T) {
	for _, tc := range []struct {
		used, total uint64
		want        int
	}{{0, 0, 0}, {5, 0, 0}, {1, 3, 33}, {3, 3, 100}, {4, 3, 100}, {1 << 63, 1<<64 - 1, 50}} {
		if got := percentOf(tc.used, tc.total); got != tc.want {
			t.Errorf("percentOf(%d, %d) = %d, want %d", tc.used, tc.total, got, tc.want)
		}
	}
}

func TestDrawsGraphs(t *testing.T) {
	windows := runtime.GOOS == "windows"
	for _, tc := range []struct {
		term, all, ctype, lang string
		want                   bool
	}{
		{"xterm", "", "", "", true},
		{"xterm", "", "", "en_US.UTF-8", true},
		{"xterm", "", "UTF-8", "C", true},
		{"xterm", "C.utf8", "C", "C", true},
		{"xterm", "C", "", "en_US.UTF-8", windows},
		{"xterm", "", "", "de_DE.ISO-8859-1", windows},
		{"linux", "", "", "en_US.UTF-8", false},
	} {
		t.Setenv("TERM", tc.term)
		t.Setenv("LC_ALL", tc.all)
		t.Setenv("LC_CTYPE", tc.ctype)
		t.Setenv("LANG", tc.lang)
		if got := drawsGraphs(); got != tc.want {
			t.Errorf("%+v: %t", tc, got)
		}
	}
}
