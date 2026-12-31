package cli

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/session"
)

// timelineApp records three sessions: one that exited 3 and was removed, one whose launch failed, and a saved
// one that still runs. The clock ends at 12:00.
func timelineApp(t *testing.T) (a *App, out, errb *bytes.Buffer) {
	t.Helper()
	out, errb = &bytes.Buffer{}, &bytes.Buffer{}
	now := time.Time{}
	a = &App{Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}, Now: func() time.Time { return now }}
	done := &session.Session{ID: "20261211-100000", Backend: "grok", Profile: "shell"}
	failed := &session.Session{ID: "20261211-103000", Backend: "grok", Profile: "shell"}
	open := &session.Session{ID: "20261211-110000", Name: "trainer", Backend: "ssh", Profile: "k0s"}
	code := 3
	for _, r := range []struct {
		at     string
		s      *session.Session
		action string
		code   *int
	}{
		{"10:00", done, "provisioning", nil},
		{"10:10", done, "setup", nil},
		{"10:10", done, "started", nil},
		{"10:30", failed, "provisioning", nil},
		{"10:40", failed, "launch_failed", nil},
		{"10:41", failed, "journal_claimed", nil},
		{"11:00", open, "provisioning", nil},
		{"11:10", open, "setup", nil},
		{"11:10", open, "started", nil},
		{"11:20", done, "exited", &code},
		{"11:30", done, "removed", nil},
		{"11:50", done, "usage", nil},
		{"12:00", nil, "", nil},
	} {
		at, err := time.Parse(time.DateTime, "2026-12-11 "+r.at+":00")
		if err != nil {
			t.Fatal(err)
		}
		now = at
		if r.s != nil {
			a.record(r.s, r.action, r.code)
		}
	}
	if err := a.Store.Save(open); err != nil {
		t.Fatal(err)
	}
	return a, out, errb
}

func TestTimelineJSON(t *testing.T) {
	a, out, _ := timelineApp(t)
	a.json = true
	if err := a.dispatch(t.Context(), []string{"timeline"}); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Items    []map[string]any `json:"items"`
		MaxReady int              `json:"max_ready"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.MaxReady != 2 || len(doc.Items) != 3 {
		t.Fatalf("timeline = %s", out)
	}
	want := []map[string]any{
		{"id": "20261211-100000", "name": nil, "backend": "grok", "profile": "shell", "start": "2026-12-11T10:00:00Z", "ready": "2026-12-11T10:10:00Z", "end": "2026-12-11T11:30:00Z", "state": "exited", "exit_code": 3.0},
		{"id": "20261211-103000", "name": nil, "backend": "grok", "profile": "shell", "start": "2026-12-11T10:30:00Z", "ready": nil, "end": "2026-12-11T10:40:00Z", "state": "failed", "exit_code": nil},
		{"id": "20261211-110000", "name": "trainer", "backend": "ssh", "profile": "k0s", "start": "2026-12-11T11:00:00Z", "ready": "2026-12-11T11:10:00Z", "end": nil, "state": "open", "exit_code": nil},
	}
	fields := fieldNames(schemaFor(t, "timeline").OutputFields[0].Items.Fields)
	for i, item := range doc.Items {
		for key, value := range want[i] {
			if item[key] != value {
				t.Errorf("item %d: %s = %v, want %v", i, key, item[key], value)
			}
		}
		for key := range item {
			if !slices.Contains(fields, key) {
				t.Errorf("schema lacks %s", key)
			}
		}
	}
}

func TestTimelineWindow(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"20261211-100000", "20261211-103000", "20261211-110000"}},
		{[]string{"--since", "45m"}, []string{"20261211-100000", "20261211-110000"}},
		{[]string{"--since", "10m"}, []string{"20261211-110000"}},
		{[]string{"20261211-103000"}, []string{"20261211-103000"}},
		{[]string{"trainer"}, []string{"20261211-110000"}},
	} {
		a, out, _ := timelineApp(t)
		if err := a.dispatch(t.Context(), append([]string{"timeline"}, tt.args...)); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n")[1:] {
			ids = append(ids, strings.Fields(line)[0])
		}
		if !slices.Equal(ids, tt.want) {
			t.Errorf("timeline %v shows %v, want %v", tt.args, ids, tt.want)
		}
	}

	a, out, errb := timelineApp(t)
	if err := a.dispatch(t.Context(), []string{"timeline", "20261111-111111"}); err != nil || out.Len() != 0 || !strings.Contains(errb.String(), "no recorded sessions") {
		t.Errorf("unknown session: %v, stdout %q, stderr %q", err, out, errb)
	}
	if err := a.dispatch(t.Context(), []string{"timeline", "--since", "0s"}); err == nil || !strings.Contains(err.Error(), "positive duration") {
		t.Errorf("--since 0s: %v", err)
	}
}

// draws renders the sessions as a terminal of the given width shows them.
func draws(t *testing.T, a *App, width int, styled, graphs bool) string {
	t.Helper()
	now := a.now()
	all, err := a.lifelines("", now)
	if err != nil {
		t.Fatal(err)
	}
	from := all[0].start
	table := timelineTable(all)
	columns := fitTimeline(&table, width-1)
	if columns == 0 {
		t.Fatalf("no room to draw in %d columns", width)
	}
	for i, l := range all {
		table.rows[i][timelineGraph] = l.draw(from, now, columns, graphs)
	}
	var b strings.Builder
	if err := table.write(&b, styled, width); err != nil {
		t.Fatal(err)
	}
	b.WriteString(timelineFooter(&table, all, from, now, now, columns, styled, graphs))
	return b.String()
}

func TestTimelineDrawing(t *testing.T) {
	a, _, _ := timelineApp(t)
	// 24 columns for two hours: 5 minutes each.
	want := `
SESSION          TIMELINE                  LASTED  RESULT
20261211-100000  ──━━━━━━━━━━━━━━━──        1h30m  exited 3
20261211-103000        ───                  10m0s  failed
trainer                      ──━━━━━━━━━━    1h0m  open

        2 ready                ████
                   ▄▄▄▄▄▄▄▄▄▄▄▄████▄▄▄▄▄▄
                   ██████████████████████
            UTC  ╵10:00      ╵11:00   now

3 sessions, at most 2 ready at once, 1 failed to launch
`
	if got := "\n" + draws(t, a, 60, false, true); got != want {
		t.Errorf("drawing:%s\nwant:%s", got, want)
	}
	plain := draws(t, a, 60, false, false)
	if !strings.Contains(plain, "--===============--") || strings.ContainsFunc(plain, func(r rune) bool { return r > 127 }) {
		t.Errorf("drawing without graphs:\n%s", plain)
	}
}

func TestTimelineFitsTheTerminal(t *testing.T) {
	a, _, _ := timelineApp(t)
	for width := 60; width <= 260; width++ {
		for line := range strings.Lines(draws(t, a, width, false, true)) {
			if n := utf8.RuneCountInString(strings.TrimRight(line, "\n")); n >= width && !strings.Contains(line, "sessions") {
				t.Fatalf("width %d: line of %d: %s", width, n, line)
			}
		}
	}
	all, err := a.lifelines("", a.now())
	if err != nil {
		t.Fatal(err)
	}
	table := timelineTable(all)
	if columns := fitTimeline(&table, 40); columns != 0 || table.head[timelineID] != "ID" {
		t.Errorf("40 columns: drawing of %d columns under %q", columns, table.head[timelineID])
	}
}

func TestTimelineColors(t *testing.T) {
	a, _, _ := timelineApp(t)
	got := draws(t, a, 120, true, true)
	for _, want := range []string{styleRed + timelineUp, styleCyan + timelineUp, styleDim + timelineIdle, paint(styleRed, "exited 3")} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestLifelineRestarts(t *testing.T) {
	at := func(minute int) time.Time { return time.Date(2026, 12, 11, 10, minute, 0, 0, time.UTC) }
	code := 1
	l := &lifeline{start: at(0), last: at(0)}
	l.add(event{Action: "started"}, at(1))
	l.add(event{Action: "exited", Code: &code}, at(2))
	l.add(event{Action: "exited", Code: &code}, at(3)) // the monitor and a wait both record it
	l.add(event{Action: "restart"}, at(5))
	if l.state != "" || l.code != nil || !l.upBetween(at(1), at(2)) || l.upBetween(at(3), at(4)) || !l.upBetween(at(5), at(6)) {
		t.Fatalf("after a restart: %+v", l)
	}
	l.add(event{Action: "timed_out"}, at(4)) // the clock went back
	if l.last != at(5) || l.result() != "timed out" {
		t.Fatalf("after the timeout: %+v", l)
	}
	l.add(event{Action: "removed"}, at(7))
	if !l.ended || l.result() != "timed out" || l.last != at(7) {
		t.Fatalf("after the removal: %+v", l)
	}
}

func TestTimelineUnknownEnd(t *testing.T) {
	a, _, _ := timelineApp(t)
	if err := a.Store.Remove("20261211-110000"); err != nil {
		t.Fatal(err)
	}
	all, err := a.lifelines("20261211-110000", a.now())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].state != "unknown" || all[0].ended || all[0].last.Format("15:04") != "11:10" {
		t.Fatalf("a session neither saved nor removed: %+v", all[0])
	}
}

func TestTimelineAxis(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if got, want := timelineAxis(now.Add(-24*time.Hour), now, now, 60, true), "╵12:00         ╵18:00         ╵Dec 11        ╵06:00      now"; got != want {
		t.Errorf("axis of a day:\n%q, want\n%q", got, want)
	}
	if got, want := timelineAxis(now.Add(-20*time.Second), now.Add(-time.Second), now, 60, false), "|11:59:40      |11:59:45       |11:59:50       |11:59:55"; got != want {
		t.Errorf("axis of 19 seconds in the past:\n%q, want\n%q", got, want)
	}
	if got, want := timelineAxis(now, now, now, 24, true), strings.Repeat(" ", 21)+"now"; got != want {
		t.Errorf("axis without a span: %q", got)
	}
	week := timelineAxis(now.Add(-7*24*time.Hour), now, now, 80, true)
	if !strings.Contains(week, "╵Dec 7") {
		t.Errorf("axis of a week: %q", week)
	}
}
