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

func TestParseDomainXML(t *testing.T) {
	d := Domain{
		Name:        "worker-1",
		UUID:        UUID{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80},
		Title:       "worker-1 (shell)",
		Description: "Backend: grok\nLabels: a=1 & <b=2>, c='3'",
		State:       Running,
	}
	d.Arch, d.CPUs, d.MemoryKiB, d.DiskKiB, d.DiskDevice = "x86_64", 8, 16384, 1000, "/dev/vda1"
	raw, err := domainDesc(d, 7)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := parseDomainXML(raw)
	if !ok || !p.hasUUID || p.uuid != d.UUID || p.name != d.Name || p.title != d.Title || p.description != d.Description || p.vcpu != 8 || p.memoryKiB != 16384 || p.currentMemKiB != 16384 {
		t.Fatalf("roundtrip mismatch: ok=%t %+v", ok, p)
	}

	// Comments, CDATA, MiB unit, self-closing description, and nested <name> must not confuse top-level fields.
	custom := `<?xml version="1.0"?>
<!-- comment with <name>wrong</name> -->
<domain type='kvm'>
  <uuid>01234567-89ab-cdef-1020-304050607080</uuid>
  <name><![CDATA[new-name]]></name>
  <memory unit='MiB'>4</memory>
  <description/>
  <metadata><app><name>nested-ignored</name></app></metadata>
</domain>`
	p, ok = parseDomainXML(custom)
	if !ok || p.uuid != d.UUID || p.name != "new-name" || p.memoryKiB != 4096 || !p.hasDescription || p.description != "" {
		t.Fatalf("custom parse: ok=%t %+v", ok, p)
	}

	for _, bad := range []string{"", "<other/>", "<domain><uuid>not-a-uuid</uuid></domain>", "<domain><name>unclosed", "<domain><!-- bad"} {
		if p, ok := parseDomainXML(bad); ok && p.hasUUID {
			t.Errorf("parseDomainXML(%q) unexpectedly accepted: %+v", bad, p)
		}
	}
}

func TestParseDomainXMLRejectsMalformedAndOverflow(t *testing.T) {
	const id = "01234567-89ab-cdef-1020-304050607080"
	for _, bad := range []string{
		"<domain><uuid>" + id + "</uuid><name>foo</bar><x>INJECTED</name></domain>",
		"<domain><uuid>" + id + "</uuid><vcpu>16</bad><x></x></domain>",
		"<domain><uuid>" + id + "</uuid></domain><domain><uuid>" + id + "</uuid></domain>",
		"<domain><uuid>" + id + "</uuid><name>a&#0;b</name></domain>",
		"<domain><uuid>" + id + "</uuid><name>a&#x01;b</name></domain>",
		"<domain><uuid>" + id + "</uuid><memory unit='KB'>18446744073709552</memory></domain>",
		"<domain><uuid>" + id + "</uuid><memory unit='MB'>18446744073710</memory></domain>",
		"<domain><uuid>" + id + "</uuid><memory unit='GB'>18446744074</memory></domain>",
		"<domain>< /></domain>",
	} {
		if p, ok := parseDomainXML(bad); ok {
			t.Errorf("parseDomainXML(%q) unexpectedly succeeded: %+v", bad, p)
		}
	}
	for _, tc := range []struct {
		unit string
		val  uint64
	}{
		{"KB", (^uint64(0))/1000 + 1},
		{"MB", (^uint64(0))/(1000*1000) + 1},
		{"GB", (^uint64(0))/(1000*1000*1000) + 1},
	} {
		if got, ok := scaleMemoryKiB(tc.val, tc.unit); ok {
			t.Errorf("scaleMemoryKiB(%d, %q) = %d, want overflow rejection", tc.val, tc.unit, got)
		}
	}
	// DOCTYPE with internal subset containing '>' must not break parsing.
	withDoctype := "<!DOCTYPE domain [<!ELEMENT domain ANY>]><domain><uuid>" + id + "</uuid><name>ok</name></domain>"
	if p, ok := parseDomainXML(withDoctype); !ok || !p.hasUUID || p.name != "ok" {
		t.Fatalf("parseDomainXML(withDoctype) = (%+v, %t), want ok", p, ok)
	}
}
