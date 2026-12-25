package libvirt

import (
	"cmp"
	"encoding/hex"
	"encoding/xml"
	"path"
	"runtime"
	"strings"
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
		Type struct {
			Arch  string `xml:"arch,attr"`
			Value string `xml:",chardata"`
		} `xml:"type"`
	} `xml:"os"`
	CPU     *cpuXML `xml:"cpu"`
	Devices struct {
		Disk      *diskXML      `xml:"disk"`
		Interface *interfaceXML `xml:"interface"`
		Console   consoleXML    `xml:"console"`
		Graphics  *graphicsXML  `xml:"graphics"`
	} `xml:"devices"`
}

// osXML names the operating system as virt-manager looks it up.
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

func (u UUID) String() string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func domainDesc(d Domain, id int32) (string, error) {
	x := domainXML{Type: "kvm", Name: d.Name, UUID: d.UUID.String(), Title: d.Title, Description: d.Description,
		Memory: memoryXML{"KiB", d.MemoryKiB}, CurrentMemory: memoryXML{"KiB", d.MemoryKiB}, VCPU: max(d.CPUs, 1)}
	if d.State.active() {
		x.ID = id
	}
	x.OS.Type.Arch, x.OS.Type.Value = d.Arch, osType
	if d.Arch == "" {
		x.OS.Type.Arch = hostArch()
	}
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
	if d.networkActive() { // virt-manager fails on an interface without one
		n := &interfaceXML{Type: "network"}
		n.MAC.Address, n.Source.Network, n.Source.Bridge, n.Target.Dev = d.MAC, d.Name, d.NIC, d.NIC
		x.Devices.Interface = n
	}
	b, err := xml.MarshalIndent(x, "", "  ")
	return string(b), err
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

func networkDesc(d Domain) (string, error) {
	n := networkXML{Name: d.Name, UUID: d.UUID.String()}
	if d.networkActive() {
		n.Forward, n.Bridge = &forwardXML{"route", d.NIC}, &bridgeXML{d.NIC}
	}
	if d.IPv4.IsValid() {
		n.IPs = append(n.IPs, ipXML{"ipv4", d.IPv4.Addr().String(), d.IPv4.Bits()})
	}
	if d.IPv6.IsValid() {
		n.IPs = append(n.IPs, ipXML{"ipv6", d.IPv6.Addr().String(), d.IPv6.Bits()})
	}
	b, err := xml.MarshalIndent(n, "", "  ")
	return string(b), err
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

type byteVal struct {
	Unit  string `xml:"unit,attr"`
	Value uint64 `xml:",chardata"`
}

// poolDesc is a dir pool standing for the machine's root filesystem, in bytes from the KiB sample.
func poolDesc(d Domain) string {
	var p poolXML
	p.Type, p.Name, p.UUID = "dir", d.Name, d.UUID.String()
	p.Capacity = byteVal{"bytes", d.DiskKiB * 1024}
	p.Allocation = byteVal{"bytes", d.DiskUsedKiB * 1024}
	p.Available = byteVal{"bytes", (d.DiskKiB - min(d.DiskUsedKiB, d.DiskKiB)) * 1024}
	p.Target.Path = "/"
	b, err := xml.Marshal(p)
	if err != nil {
		return ""
	}
	return string(b)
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

func volDesc(d Domain) string {
	v := volXML{Type: "block", Name: d.volume(), Key: d.volumePath(),
		Capacity: byteVal{"bytes", d.DiskKiB * 1024}, Allocation: byteVal{"bytes", d.DiskUsedKiB * 1024}}
	v.Target.Path, v.Target.Format.Type = d.volumePath(), cmp.Or(d.DiskFormat, "unknown")
	b, err := xml.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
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

var capabilitiesXML = func() string {
	arch := hostArch()
	return "<capabilities><host><cpu><arch>" + arch + "</arch></cpu></host><guest><os_type>" + osType +
		"</os_type><arch name='" + arch + "'><wordsize>64</wordsize><domain type='kvm'/></arch></guest></capabilities>"
}()

func capabilities() string { return capabilitiesXML }
