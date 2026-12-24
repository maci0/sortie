package libvirt

import (
	"encoding/hex"
	"encoding/xml"
	"runtime"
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
	Memory        memoryXML `xml:"memory"`
	CurrentMemory memoryXML `xml:"currentMemory"`
	VCPU          uint32    `xml:"vcpu"`
	OS            struct {
		Type struct {
			Arch  string `xml:"arch,attr"`
			Value string `xml:",chardata"`
		} `xml:"type"`
	} `xml:"os"`
	Devices struct {
		Console  consoleXML   `xml:"console"`
		Graphics *graphicsXML `xml:"graphics"`
	} `xml:"devices"`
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
	b, err := xml.MarshalIndent(x, "", "  ")
	return string(b), err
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

func capabilities() string {
	arch := hostArch()
	return "<capabilities><host><cpu><arch>" + arch + "</arch></cpu></host><guest><os_type>" + osType +
		"</os_type><arch name='" + arch + "'><wordsize>64</wordsize><domain type='kvm'/></arch></guest></capabilities>"
}
