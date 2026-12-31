package libvirt

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
)

const (
	program    = 0x20008086 // REMOTE_PROGRAM
	headerSize = 24

	// virNetMessageType
	kindCall     = 0
	kindReply    = 1
	kindMessage  = 2
	kindStream   = 3
	kindReplyFDs = 5

	// virNetMessageStatus
	statusOK       = 0
	statusError    = 1
	statusContinue = 2

	// virErrorNumber
	errNoSupport        = 3
	errRPC              = 39
	errNoDomain         = 42
	errNoNetwork        = 43
	errInvalid          = 55 // the domain is in the wrong state for the call
	errNoDomainMetadata = 80 // VIR_ERR_NO_DOMAIN_METADATA
	errUnsupported      = 84
	errNoStoragePool    = 49
	errNoStorageVol     = 50

	fromRemote = 13 // VIR_FROM_REMOTE
	levelError = 2  // VIR_ERR_ERROR

	version = 1_000_000 // libvirt's encoding of 1.0.0

	featureFDPassing     = 8  // VIR_DRV_FEATURE_FD_PASSING
	featureEventCallback = 14 // VIR_DRV_FEATURE_REMOTE_EVENT_CALLBACK: events carry callback IDs
	eventIDLifecycle     = 0  // the same for domains, networks and pools
	eventIDPoolRefresh   = 1  // VIR_STORAGE_POOL_EVENT_ID_REFRESH
)

// remote_procedure values.
const (
	procDomainGetVcpus               = 20
	procNodeGetCellsFreeMemory       = 101
	procNodeGetFreeMemory            = 102
	procNodeGetCPUStats              = 227
	procNodeGetMemoryStats           = 228
	procDomainGetCPUStats            = 262
	procNodeGetCPUMap                = 293
	procStorageVolGetInfoFlags       = 378
	procOpen                         = 1
	procClose                        = 2
	procGetType                      = 3
	procGetVersion                   = 4
	procGetMaxVcpus                  = 5
	procNodeGetInfo                  = 6
	procGetCapabilities              = 7
	procDomainCreate                 = 9
	procDomainDefineXML              = 11
	procDomainDestroy                = 12
	procDomainGetXMLDesc             = 14
	procDomainGetAutostart           = 15
	procDomainGetInfo                = 16
	procDomainGetMaxMemory           = 17
	procDomainGetMaxVcpus            = 18
	procDomainGetOSType              = 19
	procListDefinedDomains           = 21
	procLookupByID                   = 22
	procLookupByName                 = 23
	procLookupByUUID                 = 24
	procNumOfDefinedDomains          = 25
	procDomainReboot                 = 27
	procDomainResume                 = 28
	procDomainShutdown               = 33
	procDomainSuspend                = 34
	procDomainUndefine               = 35
	procListDomains                  = 37
	procNumOfDomains                 = 51
	procGetHostname                  = 59
	procSupportsFeature              = 60
	procDomainBlockStats             = 64
	procDomainInterfaceStats         = 65
	procAuthList                     = 66
	procGetURI                       = 110
	procIsSecure                     = 149
	procDomainIsActive               = 150
	procDomainIsPersistent           = 151
	procGetLibVersion                = 157
	procDomainMemoryStats            = 159
	procDomainGetJobInfo             = 163
	procHasManagedSave               = 183
	procSnapshotNum                  = 187
	procDomainGetBlockInfo           = 194
	procDomainCreateWithFlags        = 196
	procDomainGetVcpusFlags          = 200
	procDomainIsUpdated              = 202
	procDomainOpenConsole            = 201
	procDomainScreenshot             = 211
	procDomainGetState               = 212
	procDomainGetControlInfo         = 229
	procDomainUndefineFlags          = 231
	procDomainDestroyFlags           = 234
	procDomainBlockStatsFlags        = 243
	procDomainReset                  = 245
	procDomainShutdownFlags          = 258
	procDomainPMSuspendForDuration   = 261
	procDomainSetMetadata            = 264
	procDomainGetMetadata            = 265
	procDomainPMWakeup               = 267
	procListAllDomains               = 273
	procListAllSnapshots             = 274
	procDomainGetHostname            = 277
	procDomainGetJobStats            = 298
	procDomainSetMemoryStatsPeriod   = 308
	procDomainGetTime                = 337
	procNetworkGetDHCPLeases         = 341
	procConnectGetDomainCapabilities = 342
	procStoragePoolRefresh           = 83
	procStoragePoolLookupByName      = 84
	procStoragePoolLookupByUUID      = 85
	procStoragePoolLookupByVolume    = 86
	procStoragePoolGetInfo           = 87
	procStoragePoolGetXMLDesc        = 88
	procStoragePoolGetAutostart      = 89
	procStoragePoolNumOfVolumes      = 91
	procStoragePoolListVolumes       = 92
	procStorageVolDelete             = 94
	procStorageVolLookupByName       = 95
	procStorageVolLookupByKey        = 96
	procStorageVolLookupByPath       = 97
	procStorageVolGetInfo            = 98
	procStorageVolGetXMLDesc         = 99
	procStorageVolGetPath            = 100
	procStoragePoolIsActive          = 154
	procStoragePoolIsPersistent      = 155
	procListAllPools                 = 281
	procStoragePoolListAllVolumes    = 282
	procListAllNetworks              = 283
	procListAllInterfaces            = 284
	procListAllNodeDevices           = 285
	procListAllNWFilters             = 286
	procListAllSecrets               = 287
	procListNetworks                 = 38
	procNumOfNetworks                = 52
	procNetworkGetXMLDesc            = 43
	procNetworkGetAutostart          = 44
	procNetworkGetBridgeName         = 45
	procNetworkLookupByName          = 46
	procNetworkLookupByUUID          = 47
	procNetworkIsActive              = 152
	procNetworkIsPersistent          = 153
	procNetworkEventRegister         = 313
	procNetworkEventDeregister       = 314
	procEventNetworkLifecycle        = 315
	procDomainEventRegister          = 316
	procDomainEventDeregister        = 317
	procEventLifecycle               = 318
	procDomainOpenGraphicsFD         = 343
	procGetAllDomainStats            = 344
	procDomainGetFSInfo              = 349
	procDomainDefineXMLFlags         = 350
	procDomainInterfaceAddresses     = 353
	procDomainRename                 = 358
	procPoolEventRegister            = 368
	procPoolEventDeregister          = 369
	procEventPoolLifecycle           = 370
	procEventPoolRefresh             = 373
	procNodeDevEventRegister         = 374
	procNodeDevEventDeregister       = 375
	procDomainGetGuestInfo           = 418
)

type header struct {
	prog, vers uint32
	proc       int32
	kind       uint32
	serial     uint32
	status     uint32
}

func (h header) message(payload []byte) []byte {
	e := encoder{b: make([]byte, 0, 4+headerSize+len(payload))}
	e.count(4 + headerSize + len(payload)) // the length counts itself
	e.u32(h.prog)
	e.u32(h.vers)
	e.i32(h.proc)
	e.u32(h.kind)
	e.u32(h.serial)
	e.u32(h.status)
	return append(e.b, payload...)
}

// errLater means that the reply follows when the call is done.
var errLater = errors.New("reply pending")

type rpcError struct {
	code int32
	msg  string
}

func (e *rpcError) Error() string { return e.msg }

func (e *encoder) fail(err error) {
	r, ok := errors.AsType[*rpcError](err)
	if !ok {
		r = &rpcError{errRPC, err.Error()}
	}
	e.i32(r.code)
	e.i32(fromRemote)
	e.optStr(r.msg)
	e.i32(levelError)
	e.flag(false) // dom
	e.optStr(r.msg)
	e.optStr("")
	e.optStr("")
	e.i32(0)
	e.i32(0)
	e.flag(false) // net
}

func (e *encoder) domain(d *domain) {
	e.str(d.Name)
	e.b = append(e.b, d.UUID[:]...)
	if d.State.active() {
		e.i32(d.id)
	} else {
		e.i32(-1)
	}
}

// Domain list filters (virConnectListAllDomainsFlags). Each group matches when none or any of its bits
// that hold for the domain is set.
func (d *domain) listed(flags uint32) bool {
	if f := flags & (1 | 2); f != 0 {
		has := uint32(2)
		if d.State.active() {
			has = 1
		}
		if f&has == 0 {
			return false
		}
	}
	if f := flags & (4 | 8); f != 0 && f&4 == 0 { // persistent
		return false
	}
	if f := flags & (16 | 32 | 64 | 128); f != 0 {
		var state uint32
		switch d.State {
		case Running:
			state = 16
		case Paused:
			state = 32
		case Shutoff:
			state = 64
		default:
			state = 128
		}
		if f&state == 0 {
			return false
		}
	}
	if f := flags & (256 | 512); f != 0 && f&512 == 0 { // no managed save
		return false
	}
	if f := flags & (1024 | 2048); f != 0 && f&2048 == 0 { // no autostart
		return false
	}
	if f := flags & (4096 | 8192); f != 0 && f&8192 == 0 { // no snapshot
		return false
	}
	if f := flags & (16384 | 32768); f != 0 && f&32768 == 0 { // no checkpoint
		return false
	}
	return true
}

func (s *Server) encodeListAll(e *encoder, need bool, match func(*domain) bool, write func(*domain)) {
	countPos := len(e.b)
	e.count(0)
	count := 0
	for _, dom := range s.domains {
		if match(dom) {
			count++
			if need {
				write(dom)
			}
		}
	}
	if need {
		binary.BigEndian.PutUint32(e.b[countPos:], uint32(count))
	}
	e.count(count)
}

func (s *Server) encodeListLimit(e *encoder, limit int, match func(*domain) bool, write func(*domain)) {
	countPos := len(e.b)
	e.count(0)
	count := 0
	for _, dom := range s.domains {
		if count < limit && match(dom) {
			count++
			write(dom)
		}
	}
	binary.BigEndian.PutUint32(e.b[countPos:], uint32(count))
}

// call runs one request with s.mu held and encodes its reply.
func (c *client) call(h header, d *decoder, e *encoder) error {
	if h.prog != program || h.vers != 1 {
		return &rpcError{errRPC, fmt.Sprintf("unknown RPC program %#x version %d", h.prog, h.vers)}
	}
	if err := c.dispatch(h, d, e); err != nil {
		return err
	}
	return d.err
}

func (c *client) dispatch(h header, d *decoder, e *encoder) error {
	s, proc := c.s, h.proc
	switch proc {
	case procAuthList:
		e.count(1)
		e.i32(0) // REMOTE_AUTH_NONE: the socket's permissions decide who connects
	case procOpen, procClose:
	case procGetType:
		e.str("QEMU")
	case procGetVersion, procGetLibVersion:
		e.u64(version)
	case procGetHostname:
		e.str(s.Hostname)
	case procGetURI:
		e.str("qemu:///system")
	case procGetCapabilities:
		e.str(s.capabilities())
	case procConnectGetDomainCapabilities:
		emulator := d.optStr()
		arch := d.optStr()
		d.optStr() // machine
		d.optStr() // virttype
		d.u32()    // flags
		if d.err != nil {
			return d.err
		}
		e.str(domainCapabilities(emulator, arch))
	case procDomainDefineXML, procDomainDefineXMLFlags:
		xmlStr := d.str()
		if proc == procDomainDefineXMLFlags {
			d.u32() // flags
		}
		if d.err != nil {
			return d.err
		}
		return c.defineXML(h, xmlStr, e)
	case procIsSecure:
		e.i32(1)
	case procSupportsFeature:
		f := d.i32()
		e.flag(f == featureFDPassing || f == featureEventCallback)
	case procNodeGetCellsFreeMemory, procNodeGetFreeMemory, procNodeGetCPUStats, procNodeGetMemoryStats, procNodeGetCPUMap:
		return s.nodeStats(proc, d, e)
	case procNodeGetInfo:
		s.nodeInfo(e)
	case procGetMaxVcpus:
		cpus, _ := s.totals()
		e.i32(cpus)
	case procListAllDomains:
		c.listing(procDomainGetXMLDesc)
		need, flags := d.i32() != 0, d.u32()
		s.encodeListAll(e, need, func(dom *domain) bool { return dom.listed(flags) }, e.domain)
	case procNumOfDomains, procNumOfDefinedDomains:
		n := 0
		for _, dom := range s.domains {
			if dom.State.active() == (proc == procNumOfDomains) {
				n++
			}
		}
		e.count(n)
	case procListDomains, procListDefinedDomains:
		limit := int(max(d.i32(), 0))
		wantActive := proc == procListDomains
		s.encodeListLimit(e, limit, func(dom *domain) bool { return dom.State.active() == wantActive }, func(dom *domain) {
			if wantActive {
				e.i32(dom.id)
			} else {
				e.str(dom.Name)
			}
		})
	case procListAllInterfaces, procListAllNodeDevices, procListAllNWFilters, procListAllSecrets:
		e.count(0)
		e.count(0)
	case procListAllNetworks, procListAllPools:
		need, flags, active := d.i32() != 0, d.u32(), Domain.poolActive
		listProc := int32(procStoragePoolGetXMLDesc)
		if proc == procListAllNetworks {
			listProc = procNetworkGetXMLDesc
			active = Domain.networkActive
		}
		c.listing(listProc)
		mask := flags & 3
		s.encodeListAll(e, need, func(dom *domain) bool {
			has := uint32(1) // the bit for inactive ones, then the one for active ones
			if active(dom.Domain) {
				has = 2
			}
			if flags&12 == 8 || flags&48 == 16 {
				return false
			} // persistent, no autostart
			if proc == procListAllPools && flags>>6 != 0 && flags&64 == 0 {
				return false
			} // dir pools
			return mask == 0 || mask&has != 0
		}, e.object)
	case procNumOfNetworks: // virt-manager takes a failure of this and the next for a server without networks
		n := 0
		for _, dom := range s.domains {
			if dom.networkActive() {
				n++
			}
		}
		e.count(n)
	case procListNetworks:
		limit := int(max(d.i32(), 0))
		s.encodeListLimit(e, limit, func(dom *domain) bool { return dom.networkActive() }, func(dom *domain) {
			e.str(dom.Name)
		})
	case procNetworkLookupByName:
		name := d.str()
		return e.foundObject(s.object(errNoNetwork, func(x *domain) bool { return x.Name == name }))
	case procNetworkLookupByUUID:
		id := d.uuid()
		return e.foundObject(s.object(errNoNetwork, func(x *domain) bool { return x.UUID == id }))
	case procNetworkGetXMLDesc, procNetworkGetAutostart, procNetworkGetBridgeName, procNetworkIsActive, procNetworkIsPersistent:
		n, err := s.objectArg(errNoNetwork, d)
		if err != nil {
			return err
		}
		switch proc {
		case procNetworkGetXMLDesc:
			d.u32() // flags
			desc, err := networkDesc(n.Domain)
			if err != nil {
				return err
			}
			c.described(proc, n.UUID)
			e.str(desc)
		case procNetworkGetBridgeName:
			e.str(n.bridgeDev())
		case procNetworkIsActive:
			e.flag(n.networkActive())
		default:
			e.flag(proc == procNetworkIsPersistent)
		}
	case procNetworkGetDHCPLeases:
		n, err := s.objectArg(errNoNetwork, d)
		if err != nil {
			return err
		}
		macFilter := d.optStr()
		need := d.i32() != 0
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if !n.networkActive() {
			e.count(0)
			e.count(0)
			break
		}
		type lease struct {
			iface string
			mac   string
			p     netip.Prefix
		}
		var list []lease
		addLeases := func(iface, mac string, v4, v6 netip.Prefix) {
			if macFilter != "" && !strings.EqualFold(macFilter, mac) {
				return
			}
			if v4.IsValid() {
				list = append(list, lease{iface, mac, v4})
			}
			if v6.IsValid() {
				list = append(list, lease{iface, mac, v6})
			}
		}
		if n.MAC != "" {
			addLeases(n.NIC, n.MAC, n.IPv4, n.IPv6)
		}
		if n.hasTailscale() {
			addLeases("tailscale0", n.tailscaleMAC(), n.TailscaleIPv4, n.TailscaleIPv6)
		}
		if !need {
			e.count(0)
			e.count(len(list))
			break
		}
		e.count(len(list))
		host := cmp.Or(n.GuestHostname, n.Name)
		for _, l := range list {
			e.str(l.iface)
			e.i64(0) // expirytime
			e.flag(l.p.Addr().Is6())
			e.optStr(l.mac)
			e.optStr("") // iaid
			e.str(l.p.Addr().String())
			e.count(l.p.Bits())
			e.optStr(host)
			e.optStr("") // clientid
		}
		e.count(len(list))
	case procStoragePoolLookupByName:
		name := d.str()
		return e.foundObject(s.object(errNoStoragePool, func(x *domain) bool { return x.Name == name }))
	case procStoragePoolLookupByUUID:
		id := d.uuid()
		return e.foundObject(s.object(errNoStoragePool, func(x *domain) bool { return x.UUID == id }))
	case procStoragePoolGetInfo:
		p, err := s.poolArg(d)
		if err != nil {
			return err
		}
		cap, used := p.DiskKiB*1024, p.DiskUsedKiB*1024
		avail := (p.DiskKiB - min(p.DiskUsedKiB, p.DiskKiB)) * 1024
		if p.poolActive() {
			e.u32(2) // VIR_STORAGE_POOL_RUNNING
		} else {
			e.u32(0) // VIR_STORAGE_POOL_INACTIVE
		}
		e.u64(cap)
		e.u64(used)
		e.u64(avail)
	case procStoragePoolGetXMLDesc:
		p, err := s.poolArg(d)
		if err != nil {
			return err
		}
		d.u32() // flags
		c.described(proc, p.UUID)
		e.str(poolDesc(p.Domain))
	case procStoragePoolIsActive, procStoragePoolIsPersistent:
		p, err := s.poolArg(d)
		if err != nil {
			return err
		}
		e.flag(proc == procStoragePoolIsPersistent || p.poolActive())
	case procStoragePoolGetAutostart:
		if _, err := s.poolArg(d); err != nil {
			return err
		}
		e.i32(0)
	case procStoragePoolRefresh:
		if _, err := s.activePoolArg(d); err != nil {
			return err
		}
		d.u32() // flags
	case procStoragePoolNumOfVolumes:
		if _, err := s.activePoolArg(d); err != nil {
			return err
		}
		e.i32(1)
	case procStoragePoolListVolumes:
		p, err := s.activePoolArg(d)
		if err != nil {
			return err
		}
		if d.i32() < 1 { // maxnames
			e.count(0)
			break
		}
		e.count(1)
		e.str(p.volume())
	case procStoragePoolListAllVolumes:
		p, err := s.activePoolArg(d)
		if err != nil {
			return err
		}
		need := d.i32() != 0
		d.u32() // flags
		if need {
			e.count(1)
			e.vol(p)
		} else {
			e.count(0)
		}
		e.count(1)
	case procStoragePoolLookupByVolume:
		return e.foundObject(s.volArg(d))
	case procStorageVolLookupByName:
		p, err := s.activePoolArg(d)
		if err != nil {
			return err
		}
		if d.str() != p.volume() {
			return &rpcError{errNoStorageVol, noObject[errNoStorageVol]}
		}
		e.vol(p)
	case procStorageVolLookupByKey, procStorageVolLookupByPath:
		p, err := s.volume(d.str())
		if err != nil {
			return err
		}
		e.vol(p)
	case procStorageVolGetInfo, procStorageVolGetInfoFlags:
		p, err := s.volArg(d)
		if err != nil {
			return err
		}
		if proc == procStorageVolGetInfoFlags {
			d.u32()
		}
		e.i32(1) // VIR_STORAGE_VOL_BLOCK
		e.u64(p.DiskKiB * 1024)
		e.u64(p.DiskUsedKiB * 1024)
	case procStorageVolGetXMLDesc:
		p, err := s.volArg(d)
		if err != nil {
			return err
		}
		d.u32() // flags
		e.str(volDesc(p.Domain))
	case procStorageVolGetPath:
		p, err := s.volArg(d)
		if err != nil {
			return err
		}
		e.str(p.volumePath())
	case procStorageVolDelete:
		p, err := s.volArg(d)
		if err != nil {
			return err
		}
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if s.Delete == nil {
			return &rpcError{errUnsupported, "this connection cannot change sessions"}
		}
		if p.State.active() {
			return &rpcError{errInvalid, "storage volume is in use by a running session"}
		}
	case procLookupByName:
		name := d.str()
		return e.found(s.find(func(x *domain) bool { return x.Name == name }))
	case procLookupByUUID:
		id := d.uuid()
		return e.found(s.find(func(x *domain) bool { return x.UUID == id }))
	case procLookupByID:
		id := d.i32()
		return e.found(s.find(func(x *domain) bool { return x.id == id && x.State.active() }))
	case procDomainEventRegister, procNetworkEventRegister, procPoolEventRegister, procNodeDevEventRegister:
		// Any other event never fires. Registering stops the client from polling.
		eventID := d.i32()
		if d.err != nil {
			return d.err
		}
		if event, ok := registerEvents[[2]int32{proc, eventID}]; ok {
			total := 0
			for _, list := range c.callbacks {
				total += len(list)
			}
			if total >= maxCallbacks {
				return &rpcError{errInvalid, "too many event callbacks"}
			}
			c.nextCB++
			c.callbacks[event] = append(c.callbacks[event], c.nextCB)
		} else {
			c.nextCB++
		}
		e.i32(c.nextCB)
	case procDomainEventDeregister, procNetworkEventDeregister, procPoolEventDeregister, procNodeDevEventDeregister:
		id := d.i32()
		for event, list := range c.callbacks {
			c.callbacks[event] = slices.DeleteFunc(list, func(cb int32) bool { return cb == id })
		}
	case procGetAllDomainStats:
		return s.allStats(d, e)
	default:
		return c.domainCall(h, d, e)
	}
	return nil
}

func (e *encoder) found(d *domain, err error) error {
	if err == nil {
		e.domain(d)
	}
	return err
}

// poolActive tells whether the size of the root filesystem is known. Each domain is also a storage pool, so
// the client's Storage tab reports the machine's disk use. Its one volume is the source of the domain's disk,
// which is where clients look up the size of that disk.
func (d Domain) poolActive() bool { return d.DiskKiB > 0 }

// networkActive tells whether at least one interface is known. Each domain is also the network it is in.
func (d Domain) networkActive() bool { return d.MAC != "" || d.hasTailscale() }

// hasTailscale reports whether tailscale0 should be exposed as a separate interface.
func (d Domain) hasTailscale() bool {
	return (d.TailscaleIPv4.IsValid() || d.TailscaleIPv6.IsValid()) && !(d.MAC != "" && d.NIC == "tailscale0")
}

// bridgeDev is the primary interface name for the domain's libvirt network.
func (d Domain) bridgeDev() string {
	if d.MAC != "" && d.NIC != "" {
		return d.NIC
	}
	if d.hasTailscale() {
		return "tailscale0"
	}
	return d.NIC
}

// tailscaleMAC derives a stable locally-administered unicast MAC for tailscale0 (a TUN device with no hardware MAC).
func (d Domain) tailscaleMAC() string {
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x", d.UUID[0], d.UUID[1], d.UUID[2], d.UUID[3], d.UUID[4])
}

var registerEvents = map[[2]int32]int32{
	{procDomainEventRegister, eventIDLifecycle}:  procEventLifecycle,
	{procNetworkEventRegister, eventIDLifecycle}: procEventNetworkLifecycle,
	{procPoolEventRegister, eventIDLifecycle}:    procEventPoolLifecycle,
	{procPoolEventRegister, eventIDPoolRefresh}:  procEventPoolRefresh,
}

var noObject = map[int32]string{errNoNetwork: "network not found", errNoStoragePool: "storage pool not found", errNoStorageVol: "storage volume not found"}

// object finds the domain that a network or a storage pool stands for.
func (s *Server) object(missing int32, match func(*domain) bool) (*domain, error) {
	d, err := s.find(match)
	if err != nil {
		return nil, &rpcError{missing, noObject[missing]}
	}
	return d, nil
}

// objectArg reads a remote_nonnull_network or remote_nonnull_storage_pool and finds it by UUID, as arg does
// for a domain.
func (s *Server) objectArg(missing int32, d *decoder) (*domain, error) {
	d.str()
	id := d.uuid()
	if d.err != nil {
		return nil, d.err
	}
	return s.object(missing, func(x *domain) bool { return x.UUID == id })
}

func (s *Server) poolArg(d *decoder) (*domain, error) { return s.objectArg(errNoStoragePool, d) }

// activePoolArg refuses a pool whose volume is not known.
func (s *Server) activePoolArg(d *decoder) (*domain, error) {
	p, err := s.poolArg(d)
	if err == nil && !p.poolActive() {
		return nil, &rpcError{errInvalid, "storage pool is not active"}
	}
	return p, err
}

// volume finds the domain whose volume has a path, which is also its key.
func (s *Server) volume(path string) (*domain, error) {
	return s.object(errNoStorageVol, func(x *domain) bool { return x.poolActive() && x.volumePath() == path })
}

// volArg reads a remote_nonnull_storage_vol and finds it by key.
func (s *Server) volArg(d *decoder) (*domain, error) {
	d.str() // pool
	d.str() // name
	key := d.str()
	if d.err != nil {
		return nil, d.err
	}
	return s.volume(key)
}

func (e *encoder) vol(d *domain) {
	e.str(d.Name)
	e.str(d.volume())
	e.str(d.volumePath())
}

// object encodes a remote_nonnull_network or remote_nonnull_storage_pool.
func (e *encoder) object(d *domain) {
	e.str(d.Name)
	e.b = append(e.b, d.UUID[:]...)
}

func (e *encoder) foundObject(d *domain, err error) error {
	if err == nil {
		e.object(d)
	}
	return err
}

// arg reads a remote_nonnull_domain and finds it by UUID, the only part a rename keeps.
func (s *Server) arg(d *decoder) (*domain, error) {
	d.str()
	id := d.uuid()
	d.i32()
	if d.err != nil {
		return nil, d.err
	}
	return s.find(func(x *domain) bool { return x.UUID == id })
}

// runAction executes fn without holding s.mu and sends the reply for h when done.
// encode, when non-nil, writes the reply payload on success with s.mu held. The caller holds s.mu.
func (c *client) runAction(h header, fn func(context.Context) error, encode func(*encoder) error) error {
	if c.actions >= maxActions {
		return &rpcError{errInvalid, "too many concurrent actions"}
	}
	c.actions++
	c.jobs.Go(func() {
		err := fn(c.ctx)
		c.s.mu.Lock()
		c.actions--
		h.kind = kindReply
		var e encoder
		if err == nil && encode != nil {
			err = encode(&e)
		}
		if err != nil {
			h.status = statusError
			e = encoder{}
			e.fail(err)
		}
		c.send(item{msg: h.message(e.b)})
		c.s.mu.Unlock()
	})
	return errLater
}

func (c *client) defineXML(h header, raw string, e *encoder) error {
	p, ok := parseDomainXML(raw)
	if !ok || !p.hasUUID {
		return &rpcError{errUnsupported, "creating new sessions via libvirt is not supported, run: sortie run PROFILE"}
	}
	dom, err := c.s.find(func(x *domain) bool { return x.UUID == p.uuid })
	if err != nil {
		return &rpcError{errUnsupported, "creating new sessions via libvirt is not supported, run: sortie run PROFILE"}
	}
	if c.s.Edit == nil {
		return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie rename %s NAME", dom.Name)}
	}
	if p.hasVCPU && p.vcpu != max(dom.CPUs, 1) {
		return &rpcError{errUnsupported, "vCPU count is managed by the provider"}
	}
	if p.hasMemory && p.memoryKiB != dom.MemoryKiB || p.hasCurrentMem && p.currentMemKiB != dom.MemoryKiB {
		return &rpcError{errUnsupported, "memory is managed by the provider"}
	}
	if p.hasTitle && p.title != dom.Title {
		return &rpcError{errUnsupported, "title is derived from session name and profile; rename the session to change it"}
	}
	edit := DomainEdit{Description: p.description, HasDescription: p.hasDescription}
	if p.hasName && p.name != dom.Name {
		if p.name == "" {
			return &rpcError{errInvalid, "new name is empty"}
		}
		edit.Name = p.name
	}
	if edit.Name == "" && (!edit.HasDescription || edit.Description == dom.Description) {
		e.domain(dom)
		return nil
	}
	id := dom.UUID
	return c.runAction(h, func(ctx context.Context) error { return c.s.Edit(ctx, id, edit) }, func(out *encoder) error {
		return out.found(c.s.find(func(x *domain) bool { return x.UUID == id }))
	})
}

func (c *client) domainCall(h header, d *decoder, e *encoder) error {
	proc := h.proc
	switch proc {
	case procDomainCreate, procDomainCreateWithFlags,
		procDomainShutdown, procDomainShutdownFlags,
		procDomainDestroy, procDomainDestroyFlags,
		procDomainReboot, procDomainReset,
		procDomainSuspend, procDomainResume,
		procDomainPMSuspendForDuration, procDomainPMWakeup,
		procDomainUndefine, procDomainUndefineFlags,
		procDomainRename, procDomainSetMetadata, procDomainScreenshot,
		procDomainGetXMLDesc, procDomainGetAutostart, procDomainGetInfo, procDomainGetMaxMemory,
		procDomainGetMaxVcpus, procDomainGetOSType, procDomainIsActive, procDomainIsPersistent,
		procHasManagedSave, procSnapshotNum, procDomainIsUpdated, procDomainGetState, procListAllSnapshots,
		procDomainOpenConsole, procDomainOpenGraphicsFD, procDomainInterfaceAddresses,
		procDomainMemoryStats, procDomainSetMemoryStatsPeriod,
		procDomainBlockStats, procDomainBlockStatsFlags, procDomainGetBlockInfo,
		procDomainInterfaceStats, procDomainGetVcpus, procDomainGetCPUStats, procDomainGetVcpusFlags, procDomainGetHostname,
		procDomainGetFSInfo, procDomainGetGuestInfo, procDomainGetControlInfo,
		procDomainGetJobInfo, procDomainGetJobStats, procDomainGetTime, procDomainGetMetadata:
	default:
		return &rpcError{errNoSupport, fmt.Sprintf("sortie does not support this function (procedure %d)", proc)}
	}
	dom, err := c.s.arg(d)
	if err != nil {
		return err
	}
	id := dom.UUID
	switch proc {
	case procDomainCreate, procDomainCreateWithFlags:
		if proc == procDomainCreateWithFlags {
			d.u32() // flags
			if d.err != nil {
				return d.err
			}
		}
		if c.s.Start == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie start %s", dom.Name)}
		}
		if dom.State.active() {
			return &rpcError{errInvalid, "domain is already running"}
		}
		var encode func(*encoder) error
		if proc == procDomainCreateWithFlags {
			encode = func(out *encoder) error {
				return out.found(c.s.find(func(x *domain) bool { return x.UUID == id }))
			}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Start(ctx, id) }, encode)
	case procDomainShutdown, procDomainShutdownFlags, procDomainDestroy, procDomainDestroyFlags:
		if proc == procDomainShutdownFlags || proc == procDomainDestroyFlags {
			d.u32() // flags
			if d.err != nil {
				return d.err
			}
		}
		if c.s.Stop == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie stop %s", dom.Name)}
		}
		if !dom.State.active() {
			return &rpcError{errInvalid, "domain is not running"}
		}
		force := proc == procDomainDestroy || proc == procDomainDestroyFlags
		return c.runAction(h, func(ctx context.Context) error { return c.s.Stop(ctx, id, force) }, nil)
	case procDomainReboot, procDomainReset:
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if c.s.Reboot == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie restart %s", dom.Name)}
		}
		if !dom.State.active() {
			return &rpcError{errInvalid, "domain is not running"}
		}
		force := proc == procDomainReset
		return c.runAction(h, func(ctx context.Context) error { return c.s.Reboot(ctx, id, force) }, nil)
	case procDomainSuspend, procDomainPMSuspendForDuration:
		if proc == procDomainPMSuspendForDuration {
			d.u32() // target
			d.u64() // duration
			d.u32() // flags
			if d.err != nil {
				return d.err
			}
		}
		if c.s.Suspend == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie pause %s", dom.Name)}
		}
		if dom.State != Running {
			return &rpcError{errInvalid, "domain is not running"}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Suspend(ctx, id) }, nil)
	case procDomainResume:
		if c.s.Resume == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie resume %s", dom.Name)}
		}
		if dom.State != Paused {
			return &rpcError{errInvalid, "domain is not paused"}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Resume(ctx, id) }, nil)
	case procDomainPMWakeup:
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if c.s.Wake == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie resume %s", dom.Name)}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Wake(ctx, id) }, nil)
	case procDomainUndefine, procDomainUndefineFlags:
		if proc == procDomainUndefineFlags {
			d.u32() // flags
			if d.err != nil {
				return d.err
			}
		}
		if c.s.Delete == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie rm %s", dom.Name)}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Delete(ctx, id) }, nil)
	case procDomainRename:
		newName := d.optStr()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if c.s.Rename == nil {
			return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie rename %s %s", dom.Name, cmp.Or(newName, "NAME"))}
		}
		if newName == "" {
			return &rpcError{errInvalid, "new name is empty"}
		}
		return c.runAction(h, func(ctx context.Context) error { return c.s.Rename(ctx, id, newName) }, func(out *encoder) error {
			out.i32(0)
			return nil
		})
	case procDomainSetMetadata:
		kind := d.i32()
		metadata := d.optStr()
		d.optStr() // key
		d.optStr() // uri
		d.u32()    // flags
		if d.err != nil {
			return d.err
		}
		if c.s.Edit == nil {
			return &rpcError{errUnsupported, "this connection cannot change sessions"}
		}
		switch kind {
		case 0: // VIR_DOMAIN_METADATA_DESCRIPTION
			return c.runAction(h, func(ctx context.Context) error {
				return c.s.Edit(ctx, id, DomainEdit{Description: metadata, HasDescription: true})
			}, nil)
		case 1: // VIR_DOMAIN_METADATA_TITLE
			if metadata == dom.Title {
				return nil
			}
			return &rpcError{errUnsupported, "title is derived from session name and profile; rename the session to change it"}
		default:
			return &rpcError{errUnsupported, "custom XML metadata is not supported"}
		}
	case procDomainGetMetadata:
		kind := d.i32()
		uri := d.optStr()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		switch kind {
		case 0: // VIR_DOMAIN_METADATA_DESCRIPTION
			if dom.Description == "" {
				return &rpcError{errNoDomainMetadata, "metadata not found"}
			}
			e.str(dom.Description)
		case 1: // VIR_DOMAIN_METADATA_TITLE
			if dom.Title == "" {
				return &rpcError{errNoDomainMetadata, "metadata not found"}
			}
			e.str(dom.Title)
		case 2: // VIR_DOMAIN_METADATA_ELEMENT
			if uri == sessionURI && dom.Session.ID != "" {
				e.str(dom.Session.xml())
				break
			}
			if uri == "http://libosinfo.org/xmlns/libvirt/domain/1.0" && dom.OS != "" {
				var b strings.Builder
				b.WriteString(`<libosinfo:libosinfo xmlns:libosinfo="http://libosinfo.org/xmlns/libvirt/domain/1.0"><libosinfo:os id="`)
				writeXMLText(&b, dom.OS)
				b.WriteString(`"/></libosinfo:libosinfo>`)
				e.str(b.String())
				break
			}
			return &rpcError{errNoDomainMetadata, "metadata not found"}
		default:
			return &rpcError{errInvalid, "unknown metadata type"}
		}
	case procDomainMemoryStats:
		maxStats := d.u32()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		type stat struct {
			tag int32
			val uint64
		}
		stats := []stat{{6, dom.MemoryKiB}} // VIR_DOMAIN_MEMORY_STAT_ACTUAL_BALLOON
		if sample := dom.at(c.s.now()); dom.State.active() && !sample.At.IsZero() {
			unused := dom.MemoryKiB - min(sample.UsedKiB, dom.MemoryKiB)
			stats = append(stats,
				stat{4, unused},        // VIR_DOMAIN_MEMORY_STAT_UNUSED
				stat{5, dom.MemoryKiB}, // VIR_DOMAIN_MEMORY_STAT_AVAILABLE
				stat{9, uint64(sample.At.Unix())},
				stat{8, unused}, // VIR_DOMAIN_MEMORY_STAT_USABLE
			)
			if v := sample.Paging; v != nil {
				stats = append(stats, stat{0, v.SwapIn}, stat{1, v.SwapOut}, stat{2, v.Major}, stat{3, v.Minor})
			}
			if sample.Memory != nil {
				stats = append(stats, stat{10, sample.Memory.Cached})
			}
		}
		if uint32(len(stats)) > maxStats {
			stats = stats[:maxStats]
		}
		e.count(len(stats))
		for _, st := range stats {
			e.i32(st.tag)
			e.u64(st.val)
		}
	case procDomainSetMemoryStatsPeriod:
		d.i32() // period
		d.u32() // flags
	case procDomainBlockStats, procDomainBlockStatsFlags:
		path := d.str()
		nparams := int32(0)
		if proc == procDomainBlockStatsFlags {
			nparams = d.i32()
			d.u32() // flags
		}
		if d.err != nil {
			return d.err
		}
		if path != "" && (!dom.poolActive() || path != dom.volume() && path != dom.volumePath()) {
			return &rpcError{errInvalid, "unknown block device"}
		}
		sample := dom.at(c.s.now())
		if proc == procDomainBlockStats {
			rd, wr := int64(-1), int64(-1)
			if sample.IO != nil {
				rd, wr = int64(sample.IO.Reads), int64(sample.IO.Writes)
			}
			e.i64(rd)
			e.i64(int64(sample.ReadBytes))
			e.i64(wr)
			e.i64(int64(sample.WriteBytes))
			e.i64(-1)
			break
		}
		type kv struct {
			name string
			val  int64
		}
		items := []kv{{"rd_bytes", int64(sample.ReadBytes)}, {"wr_bytes", int64(sample.WriteBytes)}}
		if io := sample.IO; io != nil {
			items = append(items, kv{"rd_operations", int64(io.Reads)}, kv{"wr_operations", int64(io.Writes)}, kv{"rd_total_times", int64(io.ReadNS)}, kv{"wr_total_times", int64(io.WriteNS)})
		}
		if nparams <= 0 {
			e.count(0)
			e.count(len(items))
			break
		}
		if int(nparams) < len(items) {
			items = items[:nparams]
		}
		e.count(len(items))
		for _, it := range items {
			e.str(it.name)
			e.i32(paramLlong)
			e.i64(it.val)
		}
		e.i32(int32(len(items)))
	case procDomainGetBlockInfo:
		path := d.str()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if !dom.poolActive() || path != dom.volume() && path != dom.volumePath() {
			return &rpcError{errInvalid, "unknown block device"}
		}
		alloc := dom.DiskUsedKiB * 1024
		e.u64(alloc)
		e.u64(dom.DiskKiB * 1024)
		e.u64(alloc)
	case procDomainInterfaceStats:
		path := d.str()
		if d.err != nil {
			return d.err
		}
		validPrimary := dom.MAC != "" && path == dom.NIC
		validTS := dom.hasTailscale() && path == "tailscale0"
		if !validPrimary && !validTS {
			return &rpcError{errInvalid, "unknown network interface"}
		}
		sample := dom.at(c.s.now())
		nic, ok := sample.nic(path)
		for _, v := range [][4]uint64{nic.Rx, nic.Tx} {
			for i, n := range v {
				if !ok && (i != 0 || sample.Interfaces != nil || path != dom.bridgeDev() || sample.At.IsZero()) {
					e.i64(-1)
				} else {
					e.u64(n)
				}
			}
		}
	case procDomainGetVcpus, procDomainGetCPUStats:
		return dom.cpuStats(proc, d, e, c.s)
	case procDomainGetVcpusFlags:
		d.u32() // flags
		e.i32(int32(max(dom.CPUs, 1)))
	case procDomainGetHostname:
		d.u32() // flags
		e.str(cmp.Or(dom.GuestHostname, dom.Name))
	case procDomainGetFSInfo:
		d.u32() // flags
		if !dom.poolActive() {
			e.count(0)
			e.count(0)
			break
		}
		e.count(1)
		e.str("/")
		e.str(cmp.Or(dom.DiskDevice, "root"))
		e.str(cmp.Or(dom.DiskFormat, "unknown"))
		e.count(1)
		e.str(dom.volume())
		e.count(1)
	case procDomainGetGuestInfo:
		types := d.u32()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if !dom.State.active() {
			return &rpcError{errInvalid, "domain is not running"}
		}
		c.encodeGuestInfo(dom, types, e)
	case procDomainGetControlInfo:
		d.u32() // flags
		e.u32(0)
		e.u32(0)
		e.u64(0)
	case procDomainGetJobInfo:
		e.u32(0) // VIR_DOMAIN_JOB_NONE
		for range 11 {
			e.u64(0)
		}
	case procDomainGetJobStats:
		d.u32()  // flags
		e.i32(0) // VIR_DOMAIN_JOB_NONE
		e.count(0)
	case procDomainGetTime:
		d.u32() // flags
		if !dom.State.active() {
			return &rpcError{errInvalid, "domain is not running"}
		}
		if dom.Sample.GuestTime.IsZero() {
			return &rpcError{errNoSupport, "guest clock unavailable"}
		}
		now := dom.Sample.GuestTime.Add(c.s.now().Sub(dom.Sample.At))
		e.i64(now.Unix())
		e.u32(uint32(now.Nanosecond()))
	case procDomainScreenshot:
		screen := d.u32()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if screen != 0 {
			return &rpcError{errInvalid, "no such display"}
		}
		return c.openScreenshot(h, dom)
	case procDomainOpenConsole:
		d.optStr() // dev_name
		d.u32()    // flags
		if d.err != nil {
			return d.err
		}
		return c.openConsole(h, dom) // each domain has one console, whatever name the client gives
	case procDomainOpenGraphicsFD:
		idx := d.u32()
		d.u32() // flags
		if d.err != nil {
			return d.err
		}
		if idx != 0 {
			return &rpcError{errInvalid, "no such display"}
		}
		if err := c.openGraphics(h, dom); err != nil {
			return err
		}
		return errLater
	case procDomainGetXMLDesc:
		id := dom.id
		if d.u32()&2 != 0 { // VIR_DOMAIN_XML_INACTIVE
			id = 0
		}
		desc, err := domainDesc(dom.Domain, id)
		if err != nil {
			return err
		}
		c.described(proc, dom.UUID)
		e.str(desc)
	case procDomainGetInfo:
		e.i32(int32(dom.State)) // XDR widens the char and the short to four bytes
		e.u64(dom.MemoryKiB)
		e.u64(dom.MemoryKiB)
		e.u32(max(dom.CPUs, 1))
		e.u64(uint64(dom.at(c.s.now()).CPUTime))
	case procDomainGetMaxMemory:
		e.u64(dom.MemoryKiB)
	case procDomainGetMaxVcpus:
		e.u32(max(dom.CPUs, 1))
	case procDomainGetOSType:
		e.str(osType)
	case procDomainIsActive:
		e.flag(dom.State.active())
	case procDomainIsPersistent:
		e.flag(true)
	case procDomainGetState:
		e.i32(int32(dom.State))
		e.i32(dom.Reason)
	case procDomainGetAutostart:
		return &rpcError{errNoSupport, "autostart is not supported"}
	case procSnapshotNum, procListAllSnapshots:
		return &rpcError{errNoSupport, "snapshots are not supported"}
	case procDomainInterfaceAddresses:
		d.u32() // source
		d.u32() // flags
		type iface struct {
			name string
			mac  string
			v4   netip.Prefix
			v6   netip.Prefix
		}
		var ifaces []iface
		if dom.MAC != "" {
			ifaces = append(ifaces, iface{dom.NIC, dom.MAC, dom.IPv4, dom.IPv6})
		}
		if dom.hasTailscale() {
			ifaces = append(ifaces, iface{"tailscale0", dom.tailscaleMAC(), dom.TailscaleIPv4, dom.TailscaleIPv6})
		}
		e.count(len(ifaces))
		for _, ifc := range ifaces {
			e.str(ifc.name)
			e.optStr(ifc.mac)
			addrCount := 0
			if ifc.v4.IsValid() {
				addrCount++
			}
			if ifc.v6.IsValid() {
				addrCount++
			}
			e.count(addrCount)
			if ifc.v4.IsValid() {
				e.flag(ifc.v4.Addr().Is6()) // virIPAddrType
				e.str(ifc.v4.Addr().String())
				e.count(ifc.v4.Bits())
			}
			if ifc.v6.IsValid() {
				e.flag(ifc.v6.Addr().Is6()) // virIPAddrType
				e.str(ifc.v6.Addr().String())
				e.count(ifc.v6.Bits())
			}
		}
	default: // managed save, updated
		e.i32(0)
	}
	return nil
}

func (s *Server) totals() (cpus int32, memoryKiB uint64) {
	for _, d := range s.domains {
		if d.State.active() {
			cpus += int32(min(d.CPUs, 1<<16))
			memoryKiB += d.MemoryKiB
		}
	}
	return max(cpus, 1), max(memoryKiB, 1024) // clients divide by the CPUs and the MiB
}

// nodeInfo describes a host with the CPUs and memory of all active domains, so that the client's host totals
// are those of the fleet.
func (s *Server) nodeInfo(e *encoder) {
	cpus, memory := s.totals()
	var model [32]byte
	copy(model[:], hostArch())
	for _, b := range model {
		e.u32(uint32(b)) // char model[32]: XDR encodes each char in four bytes
	}
	e.u64(memory)
	for _, v := range [...]int32{cpus, 0, 1, 1, cpus, 1} { // cpus, MHz, NUMA nodes, sockets, cores, threads
		e.i32(v)
	}
}

// virTypedParameterType values.
const (
	paramInt    = 1
	paramUint   = 2
	paramLlong  = 3
	paramUllong = 4
	paramDouble = 5
	paramString = 7
)

// virDomainGuestInfoTypes bits.
const (
	guestInfoTimezone   = 1 << 2
	guestInfoLoad       = 1 << 7
	guestInfoOS         = 1 << 1
	guestInfoHostname   = 1 << 3
	guestInfoFilesystem = 1 << 4
	guestInfoDisks      = 1 << 5
	guestInfoInterfaces = 1 << 6
)

func (c *client) encodeGuestInfo(dom *domain, types uint32, e *encoder) {
	want := func(bit uint32) bool { return types == 0 || types&bit != 0 }
	countPos := len(e.b)
	e.count(0)
	params := 0
	addStr := func(name, val string) {
		params++
		e.str(name)
		e.i32(paramString)
		e.str(val)
	}
	addUint := func(name string, val uint32) {
		params++
		e.str(name)
		e.i32(paramUint)
		e.u32(val)
	}
	addUllong := func(name string, val uint64) {
		params++
		e.str(name)
		e.i32(paramUllong)
		e.u64(val)
	}
	if want(guestInfoTimezone) && dom.Sample.Zone != "" {
		addStr("timezone.name", dom.Sample.Zone)
		params++
		e.str("timezone.offset")
		e.i32(paramInt)
		e.i32(dom.Sample.Offset)
	}
	if want(guestInfoLoad) && dom.Sample.Load != nil {
		for i, name := range []string{"load.1m", "load.5m", "load.15m"} {
			params++
			e.str(name)
			e.i32(paramDouble)
			e.u64(math.Float64bits(dom.Sample.Load[i]))
		}
	}
	if want(guestInfoOS) {
		for _, pair := range [][2]string{{"os.id", dom.OSID}, {"os.name", dom.Distro}, {"os.version", dom.OSVersion}, {"os.version-id", dom.VersionID}, {"os.kernel-version", dom.KernelVersion}} {
			if pair[1] != "" {
				addStr(pair[0], pair[1])
			}
		}
		if dom.OSName != "" {
			addStr("os.pretty-name", dom.OSName)
		}
		if dom.KernelRelease != "" {
			addStr("os.kernel-release", dom.KernelRelease)
		}
		addStr("os.machine", cmp.Or(dom.Arch, hostArch()))
	}
	if want(guestInfoHostname) {
		addStr("hostname", cmp.Or(dom.GuestHostname, dom.Name))
	}
	if want(guestInfoFilesystem) && dom.poolActive() {
		addUint("fs.count", 1)
		addStr("fs.0.name", cmp.Or(dom.DiskDevice, "root"))
		addStr("fs.0.mountpoint", "/")
		addStr("fs.0.fstype", cmp.Or(dom.DiskFormat, "unknown"))
		addUllong("fs.0.total-bytes", dom.DiskKiB*1024)
		addUllong("fs.0.used-bytes", dom.DiskUsedKiB*1024)
		addUint("fs.0.disk.count", 1)
		addStr("fs.0.disk.0.alias", dom.volume())
		addStr("fs.0.disk.0.device", cmp.Or(dom.DiskDevice, "root"))
	}
	if want(guestInfoDisks) && dom.poolActive() {
		addUint("disk.count", 1)
		addStr("disk.0.name", cmp.Or(dom.DiskDevice, "root"))
		addStr("disk.0.alias", dom.volume())
	}
	if want(guestInfoInterfaces) && dom.networkActive() {
		type giface struct {
			name string
			mac  string
			v4   netip.Prefix
			v6   netip.Prefix
		}
		var ifaces []giface
		if dom.MAC != "" {
			ifaces = append(ifaces, giface{dom.NIC, dom.MAC, dom.IPv4, dom.IPv6})
		}
		if dom.hasTailscale() {
			ifaces = append(ifaces, giface{"tailscale0", dom.tailscaleMAC(), dom.TailscaleIPv4, dom.TailscaleIPv6})
		}
		addUint("if.count", uint32(len(ifaces)))
		for i, ifc := range ifaces {
			ifPfx := fmt.Sprintf("if.%d.", i)
			addStr(ifPfx+"name", ifc.name)
			addStr(ifPfx+"hwaddr", ifc.mac)
			addrCount := 0
			if ifc.v4.IsValid() {
				addrCount++
			}
			if ifc.v6.IsValid() {
				addrCount++
			}
			addUint(ifPfx+"addr.count", uint32(addrCount))
			idx := 0
			addAddr := func(kind, addr string, prefix int) {
				pfx := fmt.Sprintf("%saddr.%d.", ifPfx, idx)
				addStr(pfx+"type", kind)
				addStr(pfx+"addr", addr)
				addUint(pfx+"prefix", uint32(prefix))
				idx++
			}
			if ifc.v4.IsValid() {
				addAddr("ipv4", ifc.v4.Addr().String(), ifc.v4.Bits())
			}
			if ifc.v6.IsValid() {
				addAddr("ipv6", ifc.v6.Addr().String(), ifc.v6.Bits())
			}
		}
	}
	binary.BigEndian.PutUint32(e.b[countPos:], uint32(params))
}

func (s *Server) allStats(d *decoder, e *encoder) error {
	n := d.u32()
	if uint64(n) > uint64(len(d.b)/24) {
		return errShort
	}
	var want map[UUID]struct{}
	if n > 0 {
		want = make(map[UUID]struct{}, n)
		for range n {
			d.str()
			want[d.uuid()] = struct{}{}
			d.i32()
			if d.err != nil {
				return d.err
			}
		}
	}
	groups := d.u32()
	flags := d.u32()
	if d.err != nil {
		return d.err
	}
	if flags&(1<<31) != 0 && groups&^supportedStats != 0 {
		return &rpcError{errNoSupport, "unsupported statistics group"}
	}
	if groups == 0 {
		groups = supportedStats
	}
	now := s.now()
	est := len(s.domains)
	if n > 0 && int(n) < est {
		est = int(n)
	}
	e.b = slices.Grow(e.b, 4+est*512)
	countPos := len(e.b)
	e.count(0)
	count := 0
	for _, dom := range s.domains {
		if n > 0 {
			if _, ok := want[dom.UUID]; !ok {
				continue
			}
		}
		if !dom.listed(flags & 0xffff) {
			continue
		}
		count++
		e.domain(dom)
		dom.stats(e, groups, dom.at(now))
	}
	binary.BigEndian.PutUint32(e.b[countPos:], uint32(count))
	return nil
}
