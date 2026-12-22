package session

import (
	"strings"
	"testing"
	"time"
)

// hasControl lets variation selectors through so an emoji branch ("✈️" =
// U+2708 U+FE0F) stays valid, but dial parses a login user/agent with
// parseHost, which refuses any VS-bearing user. "bo️" (bo + U+FE0F,
// invisible in most renderers yet distinct from "bo") would load and fail
// only at dial time. validate must refuse VS in user/agent at ingestion
// while still accepting them in branch/dir (emoji names).
func TestValidateRejectsVariationSelectorUserAgent(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	vsUsers := []string{"bo\ufe0f", "bo\ufe00", "bo\U000e0100", "\ufe0fbo"}
	for _, u := range vsUsers {
		s := &Session{ID: NewID(time.Now()), Backend: "ssh", Transport: TransportSSH, Addr: "example.com:22", User: u}
		if err := s.validate(); err == nil {
			t.Errorf("validate accepted VS user %q", u)
		}
		if err := st.Save(s); err == nil {
			t.Errorf("Save accepted VS user %q", u)
		}
		s2 := &Session{ID: NewID(time.Now()), Backend: "ssh", Agent: u}
		if err := s2.validate(); err == nil {
			t.Errorf("validate accepted VS agent %q", u)
		}
	}
	// Emoji branch (legit VS) and plain user still validate and round-trip.
	ok := &Session{ID: NewID(time.Now()), Backend: "ssh", User: "bo", Branch: "✈️-fix", Dir: "/r/café"}
	if err := st.Save(ok); err != nil {
		t.Fatalf("Save legit emoji branch + plain user: %v", err)
	}
	got, err := st.Load(ok.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.User != "bo" || !strings.Contains(got.Branch, "\ufe0f") {
		t.Errorf("round-trip user/branch = %q / %q", got.User, got.Branch)
	}
}

// Dir absoluteness is judged past any Unicode space, not only ASCII
// (TrimLeft " "): an NBSP-padded absolute dir ("\u00a0/r/repo") must load
// like its ASCII-padded spelling.
func TestValidateDirUnicodeSpacePaddingAbsolute(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	for _, dir := range []string{" /r/repo", "\u00a0/r/repo", "\u3000/r/repo"} {
		s := &Session{ID: NewID(time.Now()), Backend: "ssh", Dir: dir}
		if err := st.Save(s); err != nil {
			t.Errorf("Save Dir %q: %v", dir, err)
		}
	}
	// A genuinely relative NBSP-padded dir is still refused (see
	// TestValidateDirUnicodeSpaceRelative).
	if err := st.Save(&Session{ID: NewID(time.Now()), Backend: "ssh", Dir: "\u00a0relative"}); err == nil {
		t.Error("Save accepted NBSP-padded relative dir")
	}
}
