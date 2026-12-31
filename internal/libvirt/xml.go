package libvirt

import (
	"cmp"
	"net/netip"
	"path"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

const hexDigits = "0123456789abcdef"

func formatUUID(dst *[36]byte, u UUID) {
	j := 0
	for i, b := range u {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			dst[j] = '-'
			j++
		}
		dst[j] = hexDigits[b>>4]
		dst[j+1] = hexDigits[b&0x0f]
		j += 2
	}
}

func writeUUID(b *strings.Builder, u UUID) {
	var buf [36]byte
	formatUUID(&buf, u)
	b.Write(buf[:])
}

func (u UUID) String() string {
	var buf [36]byte
	formatUUID(&buf, u)
	return string(buf[:])
}

func writeUint(b *strings.Builder, v uint64) {
	var buf [20]byte
	b.Write(strconv.AppendUint(buf[:0], v, 10))
}

func writeInt(b *strings.Builder, v int64) {
	var buf [20]byte
	b.Write(strconv.AppendInt(buf[:0], v, 10))
}

func isInXMLCharRange(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// writeXMLText writes s escaped identically to encoding/xml.EscapeText.
func writeXMLText(b *strings.Builder, s string) {
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		var esc string
		switch c {
		case '"':
			esc = "&#34;"
		case '\'':
			esc = "&#39;"
		case '&':
			esc = "&amp;"
		case '<':
			esc = "&lt;"
		case '>':
			esc = "&gt;"
		case '\t':
			esc = "&#x9;"
		case '\n':
			esc = "&#xA;"
		case '\r':
			esc = "&#xD;"
		default:
			if c >= 0x20 && c < 0x80 {
				i++
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if (r == utf8.RuneError && size == 1) || !isInXMLCharRange(r) {
				if start < i {
					b.WriteString(s[start:i])
				}
				b.WriteString("\uFFFD")
				i += size
				start = i
				continue
			}
			i += size
			continue
		}
		if start < i {
			b.WriteString(s[start:i])
		}
		b.WriteString(esc)
		i++
		start = i
	}
	if start < len(s) {
		b.WriteString(s[start:])
	}
}

func writeVolumePath(b *strings.Builder, d Domain) {
	writeXMLText(b, d.Name)
	b.WriteByte(':')
	writeXMLText(b, cmp.Or(d.DiskDevice, "root"))
}

const sessionURI = "urn:sortie:session:1"

func (s SessionInfo) xml() string {
	var b strings.Builder
	b.WriteString(`<session xmlns="` + sessionURI + `"`)
	attr := func(key, value string) {
		if value != "" {
			b.WriteString(" " + key + `="`)
			writeXMLText(&b, value)
			b.WriteByte('"')
		}
	}
	attr("id", s.ID)
	attr("backend", s.Backend)
	attr("provider", s.Provider)
	attr("profile", s.Profile)
	attr("created", s.Created)
	attr("cloud", s.Cloud)
	attr("gpu", s.GPU)
	if s.GPUCount > 0 {
		attr("gpu-count", strconv.Itoa(s.GPUCount))
	}
	attr("usd-per-hour", s.Rate)
	b.WriteString("/>")
	return b.String()
}

func domainDesc(d Domain, id int32) (string, error) {
	var b strings.Builder
	b.Grow(1280)
	b.WriteString(`<domain type="kvm"`)
	if d.State.active() && id != 0 {
		b.WriteString(` id="`)
		writeInt(&b, int64(id))
		b.WriteByte('"')
	}
	b.WriteString(">\n  <name>")
	writeXMLText(&b, d.Name)
	b.WriteString("</name>\n  <uuid>")
	writeUUID(&b, d.UUID)
	b.WriteString("</uuid>")
	if d.Title != "" {
		b.WriteString("\n  <title>")
		writeXMLText(&b, d.Title)
		b.WriteString("</title>")
	}
	if d.Description != "" {
		b.WriteString("\n  <description>")
		writeXMLText(&b, d.Description)
		b.WriteString("</description>")
	}
	if d.OS != "" || d.Session.ID != "" {
		b.WriteString("\n  <metadata>")
		if d.OS != "" {
			b.WriteString("\n    <libosinfo:libosinfo xmlns:libosinfo=\"http://libosinfo.org/xmlns/libvirt/domain/1.0\">\n      <libosinfo:os id=\"")
			writeXMLText(&b, d.OS)
			b.WriteString("\"></libosinfo:os>\n    </libosinfo:libosinfo>")
		}
		if d.Session.ID != "" {
			b.WriteString("\n    " + d.Session.xml())
		}
		b.WriteString("\n  </metadata>")
	}
	b.WriteString("\n  <memory unit=\"KiB\">")
	writeUint(&b, d.MemoryKiB)
	b.WriteString("</memory>\n  <currentMemory unit=\"KiB\">")
	writeUint(&b, d.MemoryKiB)
	b.WriteString("</currentMemory>\n  <vcpu>")
	writeUint(&b, uint64(max(d.CPUs, 1)))
	b.WriteString("</vcpu>\n  <os")
	if d.Firmware == "efi" {
		b.WriteString(` firmware="efi"`)
	}
	b.WriteString(">\n    <type arch=\"")
	arch := d.Arch
	if arch == "" {
		arch = hostArch()
	}
	writeXMLText(&b, arch)
	b.WriteString("\">")
	b.WriteString(osType)
	b.WriteString("</type>\n  </os>")
	if d.CPUModel != "" || d.Sockets > 0 {
		b.WriteString("\n  <cpu mode=\"custom\">")
		if d.CPUModel != "" {
			b.WriteString("\n    <model>")
			writeXMLText(&b, d.CPUModel)
			b.WriteString("</model>")
		}
		if d.Sockets > 0 {
			b.WriteString("\n    <topology sockets=\"" + strconv.Itoa(int(d.Sockets)) + "\" cores=\"" + strconv.Itoa(int(d.Cores)) + "\" threads=\"" + strconv.Itoa(int(d.Threads)) + "\"></topology>")
		}
		b.WriteString("\n  </cpu>")
	}
	b.WriteString("\n  <devices>")
	if d.Emulator != "" {
		b.WriteString("\n    <emulator>")
		writeXMLText(&b, d.Emulator)
		b.WriteString("</emulator>")
	}
	if d.poolActive() {
		vol := d.volume()
		bus := diskBus(vol)
		b.WriteString("\n    <disk type=\"block\" device=\"disk\">\n      <driver name=\"qemu\" type=\"raw\"></driver>\n      <source dev=\"")
		writeVolumePath(&b, d)
		b.WriteString("\"></source>\n      <target dev=\"")
		writeXMLText(&b, vol)
		b.WriteByte('"')
		if bus != "" {
			b.WriteString(` bus="`)
			b.WriteString(bus)
			b.WriteByte('"')
		}
		b.WriteString("></target>\n    </disk>")
	}
	link := func(state string, mtu uint32) {
		if state == "up" || state == "down" {
			b.WriteString("\n      <link state=\"" + state + "\"></link>")
		}
		if mtu > 0 {
			b.WriteString("\n      <mtu size=\"" + strconv.Itoa(int(mtu)) + "\"></mtu>")
		}
	}
	if d.MAC != "" { // virt-manager fails on an interface without one
		b.WriteString("\n    <interface type=\"network\">\n      <mac address=\"")
		writeXMLText(&b, d.MAC)
		b.WriteString("\"></mac>\n      <source network=\"")
		writeXMLText(&b, d.Name)
		b.WriteString(`" bridge="`)
		writeXMLText(&b, d.NIC)
		b.WriteString("\"></source>\n      <target dev=\"")
		writeXMLText(&b, d.NIC)
		b.WriteString("\"></target>")
		if d.NICModel != "" {
			b.WriteString("\n      <model type=\"")
			writeXMLText(&b, d.NICModel)
			b.WriteString("\"></model>")
		}
		link(d.NICLink, d.NICMTU)
		b.WriteString("\n    </interface>")
	}
	if d.hasTailscale() {
		b.WriteString("\n    <interface type=\"network\">\n      <mac address=\"")
		b.WriteString(d.tailscaleMAC())
		b.WriteString("\"></mac>\n      <source network=\"")
		writeXMLText(&b, d.Name)
		b.WriteString("\" bridge=\"tailscale0\"></source>\n      <target dev=\"tailscale0\"></target>")
		link(d.TailscaleLink, d.TailscaleMTU)
		b.WriteString("\n    </interface>")
	}
	b.WriteString("\n    <console type=\"pty\">\n      <target type=\"serial\" port=\"0\"></target>\n      <alias name=\"console0\"></alias>\n    </console>")
	if d.VNC != 0 {
		b.WriteString("\n    <graphics type=\"vnc\" port=\"")
		writeUint(&b, uint64(d.VNC))
		b.WriteString("\" autoport=\"no\" listen=\"127.0.0.1\"></graphics>")
	}
	b.WriteString("\n  </devices>\n</domain>")
	return b.String(), nil
}

func networkDesc(d Domain) (string, error) {
	var b strings.Builder
	b.Grow(384)
	b.WriteString("<network>\n  <name>")
	writeXMLText(&b, d.Name)
	b.WriteString("</name>\n  <uuid>")
	writeUUID(&b, d.UUID)
	b.WriteString("</uuid>")
	if d.networkActive() {
		dev := d.bridgeDev()
		b.WriteString("\n  <forward mode=\"route\" dev=\"")
		writeXMLText(&b, dev)
		b.WriteString("\"></forward>\n  <bridge name=\"")
		writeXMLText(&b, dev)
		b.WriteString("\"></bridge>")
	}
	var ipBuf [46]byte
	writeIP := func(family string, p netip.Prefix) {
		if !p.IsValid() {
			return
		}
		b.WriteString("\n  <ip family=\"")
		b.WriteString(family)
		b.WriteString("\" address=\"")
		b.Write(p.Addr().AppendTo(ipBuf[:0]))
		b.WriteString(`" prefix="`)
		writeInt(&b, int64(p.Bits()))
		b.WriteString("\"></ip>")
	}
	writeIP("ipv4", d.IPv4)
	writeIP("ipv6", d.IPv6)
	if d.hasTailscale() {
		writeIP("ipv4", d.TailscaleIPv4)
		writeIP("ipv6", d.TailscaleIPv6)
	}
	b.WriteString("\n</network>")
	return b.String(), nil
}

// volume names the root filesystem after its device.
func (d Domain) volume() string { return path.Base(cmp.Or(d.DiskDevice, "root")) }

// volumePath is unique per machine, since clients look a disk's size up by path in all pools.
func (d Domain) volumePath() string { return d.Name + ":" + cmp.Or(d.DiskDevice, "root") }

// diskBus tells the bus from the kernel's name for a disk, or returns "" for one that does not.
func diskBus(name string) string {
	switch {
	case strings.HasPrefix(name, "vd"):
		return "virtio"
	case strings.HasPrefix(name, "sd"):
		return "scsi"
	case strings.HasPrefix(name, "nvme"):
		return "nvme"
	case strings.HasPrefix(name, "xvd"):
		return "xen"
	default:
		return ""
	}
}

// poolDesc is a dir pool standing for the machine's root filesystem, in bytes from the KiB sample.
func poolDesc(d Domain) string {
	var b strings.Builder
	b.Grow(384)
	b.WriteString(`<pool type="dir"><name>`)
	writeXMLText(&b, d.Name)
	b.WriteString(`</name><uuid>`)
	writeUUID(&b, d.UUID)
	b.WriteString(`</uuid><capacity unit="bytes">`)
	writeUint(&b, d.DiskKiB*1024)
	b.WriteString(`</capacity><allocation unit="bytes">`)
	writeUint(&b, d.DiskUsedKiB*1024)
	b.WriteString(`</allocation><available unit="bytes">`)
	writeUint(&b, (d.DiskKiB-min(d.DiskUsedKiB, d.DiskKiB))*1024)
	b.WriteString(`</available><target><path>/</path></target></pool>`)
	return b.String()
}

func volDesc(d Domain) string {
	var b strings.Builder
	b.Grow(384)
	b.WriteString(`<volume type="block"><name>`)
	writeXMLText(&b, d.volume())
	b.WriteString(`</name><key>`)
	writeVolumePath(&b, d)
	b.WriteString(`</key><capacity unit="bytes">`)
	writeUint(&b, d.DiskKiB*1024)
	b.WriteString(`</capacity><allocation unit="bytes">`)
	writeUint(&b, d.DiskUsedKiB*1024)
	b.WriteString(`</allocation><target><path>`)
	writeVolumePath(&b, d)
	b.WriteString(`</path><format type="`)
	writeXMLText(&b, cmp.Or(d.DiskFormat, "unknown"))
	b.WriteString(`"></format></target></volume>`)
	return b.String()
}

const osType = "hvm"

func hostArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64"
	default:
		return "x86_64"
	}
}

// capabilities describes the same single fleet node as nodeInfo and freecell.
func (s *Server) capabilities() string {
	cpus, memory := s.totals()
	var b strings.Builder
	arch := hostArch()
	b.WriteString("<capabilities><host><cpu><arch>" + arch + "</arch></cpu>")
	if cpus <= 16384 { // REMOTE_CPUMAP_MAX bytes × 8
		b.WriteString("<topology><cells num='1'><cell id='0'><memory unit='KiB'>")
		writeUint(&b, memory)
		b.WriteString("</memory><cpus num='" + strconv.Itoa(int(cpus)) + "'>")
		for i := range cpus {
			b.WriteString("<cpu id='")
			writeInt(&b, int64(i))
			b.WriteString("'/>")
		}
		b.WriteString("</cpus></cell></cells></topology>")
	}
	b.WriteString("</host>")
	seen := map[string]bool{}
	guest := func(a string) {
		if seen[a] {
			return
		}
		seen[a] = true
		b.WriteString("<guest><os_type>" + osType + "</os_type><arch name='")
		writeXMLText(&b, a)
		b.WriteString("'><wordsize>64</wordsize><domain type='kvm'/></arch></guest>")
	}
	guest(arch)
	for _, d := range s.domains {
		if d.Arch != "" {
			guest(d.Arch)
		}
	}
	b.WriteString("</capabilities>")
	return b.String()
}

func domainCapabilities(emulator, arch string) string {
	if arch == "" {
		arch = hostArch()
	}
	var b strings.Builder
	b.Grow(224)
	b.WriteString("<domainCapabilities>")
	if emulator != "" {
		b.WriteString("<path>")
		writeXMLText(&b, emulator)
		b.WriteString("</path>")
	}
	b.WriteString("<domain>kvm</domain><arch>")
	writeXMLText(&b, arch)
	b.WriteString("</arch><vcpu max='65536'/><os supported='yes'/><devices><disk supported='yes'/><graphics supported='yes'/></devices></domainCapabilities>")
	return b.String()
}

// parsedDomain holds the fields extracted from a client-supplied <domain> XML.
type parsedDomain struct {
	uuid           UUID
	hasUUID        bool
	name           string
	hasName        bool
	title          string
	hasTitle       bool
	description    string
	hasDescription bool
	vcpu           uint32
	hasVCPU        bool
	memoryKiB      uint64
	hasMemory      bool
	currentMemKiB  uint64
	hasCurrentMem  bool
}

func parseUUID(s string) (u UUID, ok bool) {
	s = strings.TrimSpace(s)
	var hexStr [32]byte
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' {
			if len(s) != 36 || (i != 8 && i != 13 && i != 18 && i != 23) {
				return u, false
			}
			continue
		}
		if n >= 32 {
			return u, false
		}
		hexStr[n] = c
		n++
	}
	if n != 32 {
		return u, false
	}
	fromHex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		default:
			return 0, false
		}
	}
	for i := range 16 {
		hi, ok1 := fromHex(hexStr[2*i])
		lo, ok2 := fromHex(hexStr[2*i+1])
		if !ok1 || !ok2 {
			return u, false
		}
		u[i] = hi<<4 | lo
	}
	return u, true
}

func unescapeXMLText(s string) (string, bool) {
	if !strings.ContainsRune(s, '&') {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '&' {
			b.WriteByte(s[i])
			i++
			continue
		}
		semi := strings.IndexByte(s[i:], ';')
		if semi < 0 {
			return "", false
		}
		ent := s[i+1 : i+semi]
		switch ent {
		case "amp":
			b.WriteByte('&')
		case "lt":
			b.WriteByte('<')
		case "gt":
			b.WriteByte('>')
		case "quot":
			b.WriteByte('"')
		case "apos":
			b.WriteByte('\'')
		default:
			if !strings.HasPrefix(ent, "#") {
				return "", false
			}
			var r uint64
			var err error
			if strings.HasPrefix(ent, "#x") || strings.HasPrefix(ent, "#X") {
				r, err = strconv.ParseUint(ent[2:], 16, 32)
			} else {
				r, err = strconv.ParseUint(ent[1:], 10, 32)
			}
			if err != nil || !isInXMLCharRange(rune(r)) {
				return "", false
			}
			b.WriteRune(rune(r))
		}
		i += semi + 1
	}
	return b.String(), true
}

func parseXMLAttr(attrs, name string) string {
	for i := 0; i < len(attrs); {
		for i < len(attrs) && (attrs[i] == ' ' || attrs[i] == '\t' || attrs[i] == '\n' || attrs[i] == '\r') {
			i++
		}
		start := i
		for i < len(attrs) && attrs[i] != '=' && attrs[i] != ' ' && attrs[i] != '\t' && attrs[i] != '\n' && attrs[i] != '\r' {
			i++
		}
		key := attrs[start:i]
		for i < len(attrs) && (attrs[i] == ' ' || attrs[i] == '\t' || attrs[i] == '\n' || attrs[i] == '\r') {
			i++
		}
		if i >= len(attrs) || attrs[i] != '=' {
			continue
		}
		i++
		for i < len(attrs) && (attrs[i] == ' ' || attrs[i] == '\t' || attrs[i] == '\n' || attrs[i] == '\r') {
			i++
		}
		if i >= len(attrs) || (attrs[i] != '"' && attrs[i] != '\'') {
			break
		}
		q := attrs[i]
		i++
		vstart := i
		for i < len(attrs) && attrs[i] != q {
			i++
		}
		val := attrs[vstart:i]
		if i < len(attrs) {
			i++
		}
		if key == name {
			if u, ok := unescapeXMLText(val); ok {
				return u
			}
			return val
		}
	}
	return ""
}

func scaleMemoryKiB(val uint64, unit string) (uint64, bool) {
	switch unit {
	case "", "KiB", "k", "K", "KB":
		if unit == "KB" {
			if val > (^uint64(0))/1000 {
				return 0, false
			}
			return (val * 1000) / 1024, true
		}
		return val, true
	case "b", "bytes":
		return val / 1024, true
	case "MiB", "M":
		if val > (^uint64(0))>>10 {
			return 0, false
		}
		return val << 10, true
	case "MB":
		if val > (^uint64(0))/(1000*1000) {
			return 0, false
		}
		return (val * 1000 * 1000) / 1024, true
	case "GiB", "G":
		if val > (^uint64(0))>>20 {
			return 0, false
		}
		return val << 20, true
	case "GB":
		if val > (^uint64(0))/(1000*1000*1000) {
			return 0, false
		}
		return (val * 1000 * 1000 * 1000) / 1024, true
	default:
		return 0, false
	}
}

// parseDomainXML extracts top-level domain fields from a libvirt <domain> XML document without
// importing encoding/xml.
func parseDomainXML(raw string) (parsedDomain, bool) {
	var p parsedDomain
	var stack []string
	inDomain := false
	captureTag := ""
	captureUnit := ""
	var captureBuf strings.Builder
	apply := func(tag, unit, text string) bool {
		switch tag {
		case "uuid":
			u, ok := parseUUID(text)
			if !ok {
				return false
			}
			p.uuid, p.hasUUID = u, true
		case "name":
			p.name, p.hasName = text, true
		case "title":
			p.title, p.hasTitle = text, true
		case "description":
			p.description, p.hasDescription = text, true
		case "vcpu":
			v, err := strconv.ParseUint(strings.TrimSpace(text), 10, 32)
			if err != nil {
				return false
			}
			p.vcpu, p.hasVCPU = uint32(v), true
		case "memory", "currentMemory":
			v, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
			if err != nil {
				return false
			}
			kib, ok := scaleMemoryKiB(v, unit)
			if !ok {
				return false
			}
			if tag == "memory" {
				p.memoryKiB, p.hasMemory = kib, true
			} else {
				p.currentMemKiB, p.hasCurrentMem = kib, true
			}
		}
		return true
	}
	for i := 0; i < len(raw); {
		lt := strings.IndexByte(raw[i:], '<')
		if lt < 0 {
			break
		}
		if captureTag != "" && len(stack) == 2 && lt > 0 {
			text, ok := unescapeXMLText(raw[i : i+lt])
			if !ok {
				return p, false
			}
			captureBuf.WriteString(text)
		}
		i += lt
		switch {
		case strings.HasPrefix(raw[i:], "<!--"):
			end := strings.Index(raw[i+4:], "-->")
			if end < 0 {
				return p, false
			}
			i += 4 + end + 3
			continue
		case strings.HasPrefix(raw[i:], "<![CDATA["):
			end := strings.Index(raw[i+9:], "]]>")
			if end < 0 {
				return p, false
			}
			if captureTag != "" && len(stack) == 2 {
				captureBuf.WriteString(raw[i+9 : i+9+end])
			}
			i += 9 + end + 3
			continue
		case strings.HasPrefix(raw[i:], "<?"):
			end := strings.Index(raw[i+2:], "?>")
			if end < 0 {
				return p, false
			}
			i += 2 + end + 2
			continue
		case strings.HasPrefix(raw[i:], "<!"):
			j := i + 2
			brackets := 0
			var quote byte
			for j < len(raw) {
				c := raw[j]
				if quote != 0 {
					if c == quote {
						quote = 0
					}
				} else if c == '"' || c == '\'' {
					quote = c
				} else if c == '[' {
					brackets++
				} else if c == ']' && brackets > 0 {
					brackets--
				} else if c == '>' && brackets == 0 {
					break
				}
				j++
			}
			if j >= len(raw) {
				return p, false
			}
			i = j + 1
			continue
		}
		// Find closing '>' outside quoted attributes.
		j := i + 1
		var quote byte
		for j < len(raw) {
			c := raw[j]
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else if c == '"' || c == '\'' {
				quote = c
			} else if c == '>' {
				break
			}
			j++
		}
		if j >= len(raw) {
			return p, false
		}
		tagBody := strings.TrimSpace(raw[i+1 : j])
		i = j + 1
		if tagBody == "" {
			return p, false
		}
		if strings.HasPrefix(tagBody, "/") {
			name := strings.TrimSpace(tagBody[1:])
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return p, false
			}
			if captureTag != "" && len(stack) == 2 && name == captureTag {
				if !apply(captureTag, captureUnit, captureBuf.String()) {
					return p, false
				}
				captureTag, captureUnit = "", ""
				captureBuf.Reset()
			}
			stack = stack[:len(stack)-1]
			continue
		}
		selfClose := strings.HasSuffix(tagBody, "/")
		if selfClose {
			tagBody = strings.TrimSpace(tagBody[:len(tagBody)-1])
		}
		nameEnd := strings.IndexAny(tagBody, " \t\n\r")
		name, attrs := tagBody, ""
		if nameEnd >= 0 {
			name, attrs = tagBody[:nameEnd], tagBody[nameEnd+1:]
		}
		if name == "" {
			return p, false
		}
		if len(stack) == 0 {
			if inDomain || name != "domain" {
				return p, false
			}
			inDomain = true
		} else if inDomain && len(stack) == 1 {
			switch name {
			case "uuid", "name", "title", "description", "vcpu", "memory", "currentMemory":
				unit := parseXMLAttr(attrs, "unit")
				if selfClose {
					if !apply(name, unit, "") {
						return p, false
					}
				} else {
					captureTag, captureUnit = name, unit
					captureBuf.Reset()
				}
			}
		}
		if !selfClose {
			stack = append(stack, name)
		}
	}
	return p, inDomain && len(stack) == 0
}
