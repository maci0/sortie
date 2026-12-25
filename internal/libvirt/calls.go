package libvirt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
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
	errNoSupport     = 3
	errRPC           = 39
	errNoDomain      = 42
	errNoNetwork     = 43
	errInvalid       = 55 // the domain is in the wrong state for the call
	errUnsupported   = 84
	errNoStoragePool = 49
	errNoStorageVol  = 50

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
	procOpen                      = 1
	procClose                     = 2
	procGetType                   = 3
	procGetVersion                = 4
	procGetMaxVcpus               = 5
	procNodeGetInfo               = 6
	procGetCapabilities           = 7
	procDomainCreate              = 9
	procDomainDestroy             = 12
	procDomainGetXMLDesc          = 14
	procDomainGetAutostart        = 15
	procDomainGetInfo             = 16
	procDomainGetMaxMemory        = 17
	procDomainGetMaxVcpus         = 18
	procDomainGetOSType           = 19
	procListDefinedDomains        = 21
	procLookupByID                = 22
	procLookupByName              = 23
	procLookupByUUID              = 24
	procNumOfDefinedDomains       = 25
	procDomainShutdown            = 33
	procListDomains               = 37
	procNumOfDomains              = 51
	procGetHostname               = 59
	procSupportsFeature           = 60
	procAuthList                  = 66
	procGetURI                    = 110
	procIsSecure                  = 149
	procDomainIsActive            = 150
	procDomainIsPersistent        = 151
	procGetLibVersion             = 157
	procHasManagedSave            = 183
	procSnapshotNum               = 187
	procDomainIsUpdated           = 202
	procDomainOpenConsole         = 201
	procDomainGetState            = 212
	procDomainUndefineFlags       = 231
	procDomainDestroyFlags        = 234
	procListAllDomains            = 273
	procListAllSnapshots          = 274
	procStoragePoolRefresh        = 83
	procStoragePoolLookupByName   = 84
	procStoragePoolLookupByUUID   = 85
	procStoragePoolLookupByVolume = 86
	procStoragePoolGetInfo        = 87
	procStoragePoolGetXMLDesc     = 88
	procStoragePoolGetAutostart   = 89
	procStoragePoolNumOfVolumes   = 91
	procStoragePoolListVolumes    = 92
	procStorageVolLookupByName    = 95
	procStorageVolLookupByKey     = 96
	procStorageVolLookupByPath    = 97
	procStorageVolGetInfo         = 98
	procStorageVolGetXMLDesc      = 99
	procStorageVolGetPath         = 100
	procStoragePoolIsActive       = 154
	procStoragePoolIsPersistent   = 155
	procListAllPools              = 281
	procStoragePoolListAllVolumes = 282
	procListAllNetworks           = 283
	procListAllInterfaces         = 284
	procListAllNodeDevices        = 285
	procListAllNWFilters          = 286
	procListAllSecrets            = 287
	procListNetworks              = 38
	procNumOfNetworks             = 52
	procNetworkGetXMLDesc         = 43
	procNetworkGetAutostart       = 44
	procNetworkGetBridgeName      = 45
	procNetworkLookupByName       = 46
	procNetworkLookupByUUID       = 47
	procNetworkIsActive           = 152
	procNetworkIsPersistent       = 153
	procNetworkEventRegister      = 313
	procNetworkEventDeregister    = 314
	procEventNetworkLifecycle     = 315
	procDomainEventRegister       = 316
	procDomainEventDeregister     = 317
	procEventLifecycle            = 318
	procDomainOpenGraphicsFD      = 343
	procGetAllDomainStats         = 344
	procDomainInterfaceAddresses  = 353
	procPoolEventRegister         = 368
	procPoolEventDeregister       = 369
	procEventPoolLifecycle        = 370
	procEventPoolRefresh          = 373
	procNodeDevEventRegister      = 374
	procNodeDevEventDeregister    = 375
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
		e.str(capabilities())
	case procIsSecure:
		e.i32(1)
	case procSupportsFeature:
		f := d.i32()
		e.flag(f == featureFDPassing || f == featureEventCallback)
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
			e.str(n.NIC)
		case procNetworkIsActive:
			e.flag(n.networkActive())
		default:
			e.flag(proc == procNetworkIsPersistent)
		}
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
	case procStorageVolGetInfo:
		p, err := s.volArg(d)
		if err != nil {
			return err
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
		c.nextCB++
		if event, ok := registerEvents[[2]int32{proc, d.i32()}]; ok && d.err == nil {
			c.callbacks[event] = append(c.callbacks[event], c.nextCB)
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

// networkActive tells whether the interface is known. Each domain is also the network it is in.
func (d Domain) networkActive() bool { return d.MAC != "" }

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

func (c *client) domainCall(h header, d *decoder, e *encoder) error {
	proc := h.proc
	switch proc {
	case procDomainCreate, procDomainShutdown, procDomainDestroy, procDomainDestroyFlags, procDomainUndefineFlags:
		dom, err := c.s.arg(d)
		if err != nil {
			return err
		}
		var command string
		switch proc {
		case procDomainCreate:
			command = "start"
		case procDomainUndefineFlags:
			command = "rm"
		default:
			command = "stop"
		}
		return &rpcError{errUnsupported, fmt.Sprintf("this connection cannot change sessions, run: sortie %s %s", command, dom.Name)}
	case procDomainGetXMLDesc, procDomainGetAutostart, procDomainGetInfo, procDomainGetMaxMemory,
		procDomainGetMaxVcpus, procDomainGetOSType, procDomainIsActive, procDomainIsPersistent,
		procHasManagedSave, procSnapshotNum, procDomainIsUpdated, procDomainGetState, procListAllSnapshots,
		procDomainOpenConsole, procDomainOpenGraphicsFD, procDomainInterfaceAddresses:
	default:
		return &rpcError{errNoSupport, fmt.Sprintf("sortie does not support this function (procedure %d)", proc)}
	}
	dom, err := c.s.arg(d)
	if err != nil {
		return err
	}
	switch proc {
	case procDomainOpenConsole:
		return c.openConsole(h, dom) // each domain has one console, whatever name the client gives
	case procDomainOpenGraphicsFD:
		if d.u32() != 0 {
			return &rpcError{errInvalid, "no such display"}
		}
		if err := c.openGraphics(h, dom); err != nil {
			return err
		}
		return errLater
	case procDomainGetXMLDesc:
		desc, err := domainDesc(dom.Domain, dom.id)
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
		e.i32(0) // reason
	case procListAllSnapshots:
		e.count(0)
		e.count(0)
	case procDomainInterfaceAddresses:
		d.u32() // source
		d.u32() // flags
		if dom.MAC == "" {
			e.count(0)
			break
		}
		e.count(1)
		e.str(dom.NIC)
		e.optStr(dom.MAC)
		addrCount := 0
		if dom.IPv4.IsValid() {
			addrCount++
		}
		if dom.IPv6.IsValid() {
			addrCount++
		}
		e.count(addrCount)
		if dom.IPv4.IsValid() {
			e.flag(dom.IPv4.Addr().Is6()) // virIPAddrType
			e.str(dom.IPv4.Addr().String())
			e.count(dom.IPv4.Bits())
		}
		if dom.IPv6.IsValid() {
			e.flag(dom.IPv6.Addr().Is6()) // virIPAddrType
			e.str(dom.IPv6.Addr().String())
			e.count(dom.IPv6.Bits())
		}
	default: // autostart, managed save, snapshot count, updated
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
	paramUllong = 4
	paramString = 7
)

func (s *Server) allStats(d *decoder, e *encoder) error {
	n := d.u32()
	if uint64(n) > uint64(len(d.b)) {
		return errShort
	}
	var want map[UUID]struct{}
	if n > 0 {
		want = make(map[UUID]struct{}, min(n, uint32(len(d.b)/24)+1))
		for range n {
			d.str()
			want[d.uuid()] = struct{}{}
			d.i32()
		}
	}
	d.u32() // stats: which groups; the client ignores more than it asked for
	flags := d.u32()
	if d.err != nil {
		return d.err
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
		paramsPos := len(e.b)
		e.count(0)
		params := 0
		add := func(name string, kind int32) {
			params++
			e.str(name)
			e.i32(kind)
		}
		num := func(name string, v uint64) { add(name, paramUllong); e.u64(v) }
		add("state.state", paramInt)
		e.i32(int32(dom.State))
		add("state.reason", paramInt)
		e.i32(0)
		add("vcpu.current", paramUint)
		e.u32(max(dom.CPUs, 1))
		add("vcpu.maximum", paramUint)
		e.u32(max(dom.CPUs, 1))
		if sample := dom.at(now); dom.State.active() && !sample.At.IsZero() {
			num("cpu.time", uint64(sample.CPUTime))
			num("balloon.current", dom.MemoryKiB)
			num("balloon.maximum", dom.MemoryKiB)
			num("balloon.unused", dom.MemoryKiB-min(sample.UsedKiB, dom.MemoryKiB))
			add("net.count", paramUint)
			e.u32(1)
			add("net.0.name", paramString)
			e.str("all")
			num("net.0.rx.bytes", sample.RxBytes)
			num("net.0.tx.bytes", sample.TxBytes)
			add("block.count", paramUint)
			e.u32(1)
			add("block.0.name", paramString)
			e.str("all")
			num("block.0.rd.bytes", sample.ReadBytes)
			num("block.0.wr.bytes", sample.WriteBytes)
		}
		binary.BigEndian.PutUint32(e.b[paramsPos:], uint32(params))
	}
	binary.BigEndian.PutUint32(e.b[countPos:], uint32(count))
	return nil
}
