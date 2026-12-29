package libvirt

import (
	"encoding/hex"
	"encoding/xml"
	"net/netip"
	"testing"
)

type memoryXML struct {
	Unit  string `xml:"unit,attr"`
	Value uint64 `xml:",chardata"`
}

type domainXML struct {
	XMLName       xml.Name  `xml:"domain"`
	Type          string    `xml:"type,attr"`
	ID            int32     `xml:"id,attr,omitempty"`
	Name          string    `xml:"name"`
	UUID          string    `xml:"uuid"`
	Title         string    `xml:"title,omitempty"`
	Description   string    `xml:"description,omitempty"`
	Metadata      *osXML    `xml:"metadata"`
	Memory        memoryXML `xml:"memory"`
	CurrentMemory memoryXML `xml:"currentMemory"`
	VCPU          uint32    `xml:"vcpu"`
	OS            struct {
		Firmware string `xml:"firmware,attr,omitempty"`
		Type     struct {
			Arch  string `xml:"arch,attr"`
			Value string `xml:",chardata"`
		} `xml:"type"`
	} `xml:"os"`
	CPU     *cpuXML `xml:"cpu"`
	Devices struct {
		Emulator   string         `xml:"emulator,omitempty"`
		Disk       *diskXML       `xml:"disk"`
		Interfaces []interfaceXML `xml:"interface"`
		Console    consoleXML     `xml:"console"`
		Graphics   *graphicsXML   `xml:"graphics"`
	} `xml:"devices"`
}

type osXML struct {
	Info struct {
		Space string `xml:"xmlns:libosinfo,attr"`
		OS    struct {
			ID string `xml:"id,attr"`
		} `xml:"libosinfo:os"`
	} `xml:"libosinfo:libosinfo"`
}

type cpuXML struct {
	Mode  string `xml:"mode,attr"`
	Model string `xml:"model"`
}

type diskXML struct {
	Type   string `xml:"type,attr"`
	Device string `xml:"device,attr"`
	Driver struct {
		Name string `xml:"name,attr"`
		Type string `xml:"type,attr"`
	} `xml:"driver"`
	Source struct {
		Dev string `xml:"dev,attr"`
	} `xml:"source"`
	Target struct {
		Dev string `xml:"dev,attr"`
		Bus string `xml:"bus,attr,omitempty"`
	} `xml:"target"`
}

type interfaceXML struct {
	Type string `xml:"type,attr"`
	MAC  struct {
		Address string `xml:"address,attr"`
	} `xml:"mac"`
	Source struct {
		Network string `xml:"network,attr"`
		Bridge  string `xml:"bridge,attr"`
	} `xml:"source"`
	Target struct {
		Dev string `xml:"dev,attr"`
	} `xml:"target"`
	Model *struct {
		Type string `xml:"type,attr"`
	} `xml:"model"`
}

type consoleXML struct {
	Type   string `xml:"type,attr"`
	Target struct {
		Type string `xml:"type,attr"`
		Port int    `xml:"port,attr"`
	} `xml:"target"`
	Alias struct {
		Name string `xml:"name,attr"`
	} `xml:"alias"`
}

type graphicsXML struct {
	Type     string `xml:"type,attr"`
	Port     uint16 `xml:"port,attr"`
	AutoPort string `xml:"autoport,attr"`
	Listen   string `xml:"listen,attr"`
}

type networkXML struct {
	XMLName xml.Name    `xml:"network"`
	Name    string      `xml:"name"`
	UUID    string      `xml:"uuid"`
	Forward *forwardXML `xml:"forward"`
	Bridge  *bridgeXML  `xml:"bridge"`
	IPs     []ipXML     `xml:"ip"`
}

type forwardXML struct {
	Mode string `xml:"mode,attr"`
	Dev  string `xml:"dev,attr"`
}

type bridgeXML struct {
	Name string `xml:"name,attr"`
}

type ipXML struct {
	Family  string `xml:"family,attr"`
	Address string `xml:"address,attr"`
	Prefix  int    `xml:"prefix,attr"`
}

type byteVal struct {
	Unit  string `xml:"unit,attr"`
	Value uint64 `xml:",chardata"`
}

type poolXML struct {
	XMLName    xml.Name `xml:"pool"`
	Type       string   `xml:"type,attr"`
	Name       string   `xml:"name"`
	UUID       string   `xml:"uuid"`
	Capacity   byteVal  `xml:"capacity"`
	Allocation byteVal  `xml:"allocation"`
	Available  byteVal  `xml:"available"`
	Target     struct {
		Path string `xml:"path"`
	} `xml:"target"`
}

type volXML struct {
	XMLName    xml.Name `xml:"volume"`
	Type       string   `xml:"type,attr"`
	Name       string   `xml:"name"`
	Key        string   `xml:"key"`
	Capacity   byteVal  `xml:"capacity"`
	Allocation byteVal  `xml:"allocation"`
	Target     struct {
		Path   string `xml:"path"`
		Format struct {
			Type string `xml:"type,attr"`
		} `xml:"format"`
	} `xml:"target"`
}

func refUUIDString(u UUID) string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func refDomainDesc(d Domain, id int32) string {
	x := domainXML{
		Type:          "kvm",
		Name:          d.Name,
		UUID:          refUUIDString(d.UUID),
		Title:         d.Title,
		Description:   d.Description,
		Memory:        memoryXML{"KiB", d.MemoryKiB},
		CurrentMemory: memoryXML{"KiB", d.MemoryKiB},
		VCPU:          max(d.CPUs, 1),
	}
	if d.State.active() {
		x.ID = id
	}
	if d.Firmware == "efi" {
		x.OS.Firmware = "efi"
	}
	x.OS.Type.Arch, x.OS.Type.Value = d.Arch, osType
	if d.Arch == "" {
		x.OS.Type.Arch = hostArch()
	}
	x.Devices.Emulator = d.Emulator
	x.Devices.Console.Type, x.Devices.Console.Target.Type, x.Devices.Console.Alias.Name = "pty", "serial", "console0"
	if d.VNC != 0 {
		x.Devices.Graphics = &graphicsXML{"vnc", d.VNC, "no", "127.0.0.1"}
	}
	if d.OS != "" {
		x.Metadata = &osXML{}
		x.Metadata.Info.Space, x.Metadata.Info.OS.ID = "http://libosinfo.org/xmlns/libvirt/domain/1.0", d.OS
	}
	if d.CPUModel != "" {
		x.CPU = &cpuXML{"custom", d.CPUModel}
	}
	if d.poolActive() {
		k := &diskXML{Type: "block", Device: "disk"}
		k.Driver.Name, k.Driver.Type = "qemu", "raw"
		k.Source.Dev, k.Target.Dev, k.Target.Bus = d.volumePath(), d.volume(), diskBus(d.volume())
		x.Devices.Disk = k
	}
	if d.MAC != "" {
		n := interfaceXML{Type: "network"}
		n.MAC.Address, n.Source.Network, n.Source.Bridge, n.Target.Dev = d.MAC, d.Name, d.NIC, d.NIC
		if d.NICModel != "" {
			n.Model = &struct {
				Type string `xml:"type,attr"`
			}{d.NICModel}
		}
		x.Devices.Interfaces = append(x.Devices.Interfaces, n)
	}
	if d.hasTailscale() {
		n := interfaceXML{Type: "network"}
		n.MAC.Address, n.Source.Network, n.Source.Bridge, n.Target.Dev = d.tailscaleMAC(), d.Name, "tailscale0", "tailscale0"
		x.Devices.Interfaces = append(x.Devices.Interfaces, n)
	}
	b, _ := xml.MarshalIndent(x, "", "  ")
	return string(b)
}

func refNetworkDesc(d Domain) string {
	n := networkXML{Name: d.Name, UUID: refUUIDString(d.UUID)}
	if d.networkActive() {
		dev := d.bridgeDev()
		n.Forward, n.Bridge = &forwardXML{"route", dev}, &bridgeXML{dev}
	}
	if d.IPv4.IsValid() {
		n.IPs = append(n.IPs, ipXML{"ipv4", d.IPv4.Addr().String(), d.IPv4.Bits()})
	}
	if d.IPv6.IsValid() {
		n.IPs = append(n.IPs, ipXML{"ipv6", d.IPv6.Addr().String(), d.IPv6.Bits()})
	}
	if d.hasTailscale() {
		if d.TailscaleIPv4.IsValid() {
			n.IPs = append(n.IPs, ipXML{"ipv4", d.TailscaleIPv4.Addr().String(), d.TailscaleIPv4.Bits()})
		}
		if d.TailscaleIPv6.IsValid() {
			n.IPs = append(n.IPs, ipXML{"ipv6", d.TailscaleIPv6.Addr().String(), d.TailscaleIPv6.Bits()})
		}
	}
	b, _ := xml.MarshalIndent(n, "", "  ")
	return string(b)
}

func refPoolDesc(d Domain) string {
	var p poolXML
	p.Type, p.Name, p.UUID = "dir", d.Name, refUUIDString(d.UUID)
	p.Capacity = byteVal{"bytes", d.DiskKiB * 1024}
	p.Allocation = byteVal{"bytes", d.DiskUsedKiB * 1024}
	p.Available = byteVal{"bytes", (d.DiskKiB - min(d.DiskUsedKiB, d.DiskKiB)) * 1024}
	p.Target.Path = "/"
	b, _ := xml.Marshal(p)
	return string(b)
}

func refVolDesc(d Domain) string {
	v := volXML{
		Type:       "block",
		Name:       d.volume(),
		Key:        d.volumePath(),
		Capacity:   byteVal{"bytes", d.DiskKiB * 1024},
		Allocation: byteVal{"bytes", d.DiskUsedKiB * 1024},
	}
	v.Target.Path, v.Target.Format.Type = d.volumePath(), func() string {
		if d.DiskFormat != "" {
			return d.DiskFormat
		}
		return "unknown"
	}()
	b, _ := xml.Marshal(v)
	return string(b)
}

func TestXMLByteExact(t *testing.T) {
	v4 := netip.MustParsePrefix("10.0.0.2/24")
	v6 := netip.MustParsePrefix("fd00::2/64")
	cases := []struct {
		name string
		d    Domain
		id   int32
	}{
		{"minimal-inactive", Domain{Name: "m", UUID: UUID{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}, State: Shutoff}, 5},
		{"active-id-zero", Domain{Name: "z", UUID: UUID{2}, State: Running}, 0},
		{"full-special-chars", Domain{
			Name:          "a<b>&\"'c\td\ne\rf",
			UUID:          UUID{0xde, 0xad, 0xbe, 0xef, 0xca, 0xfe, 0xba, 0xbe, 1, 2, 3, 4, 5, 6, 7, 8},
			Title:         "caf\u00e9 & <bad>\x00\xff",
			Description:   "line1\nline2\t\"quoted\" 'single' \x07",
			State:         Running,
			Arch:          "aarch64",
			CPUs:          16,
			CPUModel:      "Neoverse-N1",
			Emulator:      "Firecracker & <vmm>",
			Firmware:      "efi",
			MemoryKiB:     32 << 20,
			OS:            "http://example.com/os?a=1&b=2",
			DiskKiB:       50 << 20,
			DiskDevice:    "/dev/vda1",
			DiskFormat:    "qcow2",
			NIC:           "enp0s3",
			NICModel:      "virtio",
			MAC:           "52:54:00:aa:bb:cc",
			IPv4:          v4,
			IPv6:          v6,
			TailscaleIPv4: netip.MustParsePrefix("100.64.1.2/32"),
			TailscaleIPv6: netip.MustParsePrefix("fd7a:115c:a1e0::1/128"),
			VNC:           5902,
			DiskUsedKiB:   60 << 20, // exceeds DiskKiB
		}, 99},
		{"disk-no-bus", Domain{
			Name:       "nobus",
			UUID:       UUID{9},
			State:      Paused,
			DiskKiB:    1024,
			DiskDevice: "/dev/mapper/root",
		}, 3},
		{"ipv4-only", Domain{
			Name:  "v4",
			UUID:  UUID{4},
			State: Shutoff,
			IPv4:  v4,
		}, 0},
		{"ipv6-only", Domain{
			Name:  "v6",
			UUID:  UUID{6},
			State: Shutoff,
			IPv6:  v6,
		}, 0},
		{"tailscale-only", Domain{
			Name:          "ts",
			UUID:          UUID{7, 8, 9, 10, 11},
			State:         Running,
			TailscaleIPv4: netip.MustParsePrefix("100.64.9.9/32"),
		}, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDom, err := domainDesc(tc.d, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if want := refDomainDesc(tc.d, tc.id); gotDom != want {
				t.Fatalf("domainDesc mismatch:\ngot:\n%s\nwant:\n%s", gotDom, want)
			}
			gotNet, err := networkDesc(tc.d)
			if err != nil {
				t.Fatal(err)
			}
			if want := refNetworkDesc(tc.d); gotNet != want {
				t.Fatalf("networkDesc mismatch:\ngot:\n%s\nwant:\n%s", gotNet, want)
			}
			if got, want := poolDesc(tc.d), refPoolDesc(tc.d); got != want {
				t.Fatalf("poolDesc mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
			if got, want := volDesc(tc.d), refVolDesc(tc.d); got != want {
				t.Fatalf("volDesc mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
			if got, want := tc.d.UUID.String(), refUUIDString(tc.d.UUID); got != want {
				t.Fatalf("UUID.String() = %q, want %q", got, want)
			}
		})
	}
}
