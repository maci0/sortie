package libvirt

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"
)

func TestWriteXMLTextMatchesStdlib(t *testing.T) {
	var allControls strings.Builder
	for b := range byte(0x20) {
		allControls.WriteByte(b)
	}
	cases := []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"plain-ascii", "worker-01: /dev/vda1 (ok)"},
		{"ascii-specials", "\"'&<>\t\n\r"},
		{"mixed-specials", "a<b>&\"'c\td\ne\rf"},
		{"controls-0x00-0x1f", allControls.String()},
		{"valid-utf8", "caf\u00e9 \u2014 \u65e5\u672c\u8a9e \U0001f680 \uFFFD"},
		{"utf8-nonchars", "x\uFFFEy\uFFFFz"},
		{"invalid-utf8-single", "a\xffb\x80c\xc3d"},
		{"invalid-utf8-truncated", "\xe2\x82end"},
		{"invalid-utf8-surrogate", "s\xed\xa0\x80e"},
		{"utf8-around-specials", "caf\u00e9 & <\u65e5\u672c\u8a9e>\x00\xff\"ok\""},
		{"valid-at-range-bounds", "\u0020\uD7FF\uE000\uFFFD\U00010000\U0010FFFF"},
		{"trailing-invalid", "ok\x01"},
		{"leading-invalid", "\x01ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got strings.Builder
			writeXMLText(&got, tc.in)
			var want bytes.Buffer
			if err := xml.EscapeText(&want, []byte(tc.in)); err != nil {
				t.Fatal(err)
			}
			if got.String() != want.String() {
				t.Fatalf("writeXMLText(%q) = %q, want %q", tc.in, got.String(), want.String())
			}
		})
	}
}
