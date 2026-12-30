// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"fmt"

	"github.com/sineferro/cuckoo/internal/bits"
)

// status is a command's answer.
type status byte

// The answers in use.
const (
	ok             status = 0
	badOperation   status = 2
	badParameter   status = 3
	badResource    status = 5
	limitExceeded  status = 8
	badState       status = 9
	badIndex       status = 0xa
	noResources    status = 0xf
	badInputLength status = 0x50
)

// The command queue has an entry for each command, with the first bytes of what goes in and comes out. The rest is in a chain of
// blocks.
const (
	entrySize   = 1 << logCommandSize
	inline      = 16
	headerSize  = 8
	blockData   = 512
	blockSize   = 576
	blockNext   = 560
	maxCommand  = 1 << 18 // of bytes in or out
	transportIO = 7       // by PCI, the only one there is
)

// Outcomes of delivering a command, as its entry tells them.
const (
	undelivered   = 6
	badLengthIn   = 7
	badLengthOut  = 8
	badDescriptor = 0x10
)

// command does the one in an entry of the queue.
func (f *Function) command(i int) {
	n := f.nic
	n.front.Lock()
	queue, failed := uint64(f.segment.High)<<32|uint64(f.segment.Low), n.health.Failed
	known := f.segment.Queue
	n.front.Unlock()
	if !known { // it was forgotten between the bell and now
		return
	}
	switch {
	case failed:
		return
	case n.faults.LoseCommands > 0:
		n.faults.LoseCommands--
		return
	}
	at := queue + uint64(i)*entrySize
	entry := make([]byte, entrySize)
	if f.read(at, entry) != nil {
		n.complain("the command queue is not in the machine's memory", 0)
		return
	}
	listeners := f.listeners(eventCommand) // the command that makes the first is not yet waited for in that way
	outcome := f.perform(entry)
	const result, owner = 32, 60
	entry[63] = outcome << 1
	if f.write(at+result, entry[result:result+inline]) != nil || f.write(at+owner, entry[owner:]) != nil {
		return
	}
	for _, n := range listeners {
		if q := f.state.EQs[n]; q != nil {
			f.event(q, eventCommand, 0, be.AppendUint32(nil, 1<<i))
		}
	}
}

func (f *Function) perform(entry []byte) byte {
	inSize, outSize := be.Uint32(entry[4:]), be.Uint32(entry[56:])
	switch {
	case entry[0] != transportIO:
		return badDescriptor
	case inSize < headerSize || inSize > maxCommand:
		return badLengthIn
	case outSize < headerSize || outSize > maxCommand:
		return badLengthOut
	}
	in, out := make([]byte, max(inSize, inline)), make([]byte, max(outSize, inline)) // some are a little shorter
	copy(in, entry[16:32])
	block := make([]byte, blockSize)
	for rest, at := in[inline:], be.Uint64(entry[8:]); len(rest) > 0; at = be.Uint64(block[blockNext:]) {
		if f.read(at, block) != nil {
			return undelivered
		}
		rest = rest[copy(rest, block[:blockData]):]
	}
	if s := f.execute(in, out); s != ok {
		clear(out)
		out[0] = byte(s)
	}
	copy(entry[32:48], out)
	for rest, at := out[inline:], be.Uint64(entry[48:]); len(rest) > 0; at = be.Uint64(block[blockNext:]) {
		if f.read(at, block) != nil || f.write(at, rest[:min(len(rest), blockData)]) != nil {
			return undelivered
		}
		rest = rest[min(len(rest), blockData):]
	}
	return 0
}

func (f *Function) execute(in, out []byte) status {
	opcode := be.Uint16(in)
	c, known := commands[opcode]
	switch {
	case !known:
		f.nic.complain("a command that is not known", asHex(opcode))
		return badOperation
	case len(in) < c.size:
		return badInputLength
	}
	s := c.do(f, in, out)
	if s != ok {
		f.nic.Log.Debug("refused", "function", f.number, "command", named(opcode, c.name), "status", asHex(s))
	}
	return s
}

// asHex is a number as the driver's headers and its log have it.
func asHex[T ~byte | ~uint16 | ~uint32](n T) string { return fmt.Sprintf("%#x", n) }

func named(code uint16, name string) string { return asHex(code) + " " + name }

// complain tells something once.
func (n *NIC) complain(what string, number any) {
	k := complaint{what, number}
	if !n.refused[k] && len(n.refused) < 1<<10 {
		n.refused[k] = true
		n.Log.Warn(what, "number", number)
	}
}

type complaint struct {
	what   string
	number any
}

type commandKind struct {
	name string // that the driver has for it
	size int    // the least of what goes in
	do   func(f *Function, in, out []byte) status
}

func done(*Function, []byte, []byte) status { return ok }

func operation(in []byte) uint16 { return be.Uint16(in[6:]) }

// The kinds of objects that are no more than a number. Snapshots have them, so a change here changes the version in state.go.
const (
	kindDomain = 1 + iota
	kindTransport
	kindUAR
	kindTIS
	kindSharing // a domain of shared receive queues
)

func makes(kind byte) func(*Function, []byte, []byte) status {
	return func(f *Function, _, out []byte) status {
		var n uint32
		var s status
		if kind == kindUAR {
			n, s = add(&f.state, f.state.Simple, doorbellPages, kind)
		} else {
			n, s = add(&f.state, f.state.Simple, simpleObjects, kind)
		}
		be.PutUint32(out[8:], n)
		return s
	}
}

func unmakes(kind byte) func(*Function, []byte, []byte) status {
	return func(f *Function, in, _ []byte) status {
		if f.state.Simple[numberIn(in)] != kind {
			return badIndex
		}
		return destroy(f.state.Simple, numberIn(in))
	}
}

// commands has them by their codes.
var commands = map[uint16]commandKind{
	0x100: {"QUERY_HCA_CAP", inline, (*Function).abilities},
	0x101: {"QUERY_ADAPTER", inline, (*Function).adapter},
	0x102: {"INIT_HCA", inline, done},     // start
	0x103: {"TEARDOWN_HCA", inline, done}, // stop
	0x104: {"ENABLE_HCA", inline, (*Function).enable},
	0x105: {"DISABLE_HCA", inline, (*Function).enable}, // or disable, which is the same to a function that is there anyway
	0x107: {"QUERY_PAGES", inline, (*Function).queryPages},
	0x108: {"MANAGE_PAGES", inline, (*Function).managePages},
	0x109: {"SET_HCA_CAP", inline, done}, // choosing abilities: each has one value only
	0x10a: {"QUERY_ISSI", inline, (*Function).queryInterface},
	0x10b: {"SET_ISSI", inline, (*Function).setInterface},

	0x200: {"CREATE_MKEY", pageList, (*Function).createKey},
	0x202: {"DESTROY_MKEY", inline, (*Function).destroyKey},
	0x301: {"CREATE_EQ", pageList, (*Function).createEQ},
	0x302: {"DESTROY_EQ", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.EQs, uint32(in[11])) }},
	0x303: {"QUERY_EQ", inline, (*Function).queryEQ},
	0x400: {"CREATE_CQ", pageList, (*Function).createCQ},
	0x401: {"DESTROY_CQ", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.CQs, numberIn(in)) }},
	0x402: {"QUERY_CQ", inline, (*Function).queryCQ},

	0x500: {"CREATE_QP", pageList, (*Function).createPair},
	0x501: {"DESTROY_QP", inline, (*Function).destroyPair},
	0x502: {"RST2INIT_QP", pageList, change(stateReset, pairInit)},
	0x503: {"INIT2RTR_QP", pageList, change(pairInit, pairReceives)},
	0x504: {"RTR2RTS_QP", pageList, change(pairReceives, pairSends)},
	0x505: {"RTS2RTS_QP", pageList, change(pairSends, pairSends)},
	0x507: {"2ERR_QP", inline, (*Function).stopPair},
	0x50a: {"2RST_QP", inline, (*Function).resetPair},
	0x50b: {"QUERY_QP", inline, (*Function).queryPair},
	0x50d: {"MAD_IFC", inline + madSize, (*Function).managementCommand},
	0x50e: {"INIT2INIT_QP", pageList, change(pairInit, pairInit)},
	0x705: {"CREATE_XRC_SRQ", pageList, createShared(true)},
	0x706: {"DESTROY_XRC_SRQ", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.Shared, numberIn(in)) }},
	0x707: {"QUERY_XRC_SRQ", inline, (*Function).queryShared},
	0x708: {"ARM_XRC_SRQ", inline, limitShared(true)},

	0x750: {"QUERY_VPORT_STATE", inline, (*Function).queryVportState},
	0x751: {"MODIFY_VPORT_STATE", inline, (*Function).setVportState},
	0x754: {"QUERY_NIC_VPORT_CONTEXT", inline, (*Function).queryVport},
	0x755: {"MODIFY_NIC_VPORT_CONTEXT", vportContext + vportAddresses, (*Function).modifyVport},
	0x761: {"SET_ROCE_ADDRESS", 48, (*Function).setAddress},
	0x762: {"QUERY_HCA_VPORT_CONTEXT", inline, (*Function).queryFabric},
	0x765: {"QUERY_HCA_VPORT_PKEY", inline, (*Function).queryPartitions},
	0x76f: {"QUERY_VNIC_ENV", inline, (*Function).queryLosses},
	0x770: {"QUERY_VPORT_COUNTER", inline, (*Function).queryVportCounters},
	0x771: {"ALLOC_Q_COUNTER", inline, (*Function).createCounters},
	0x772: {"DEALLOC_Q_COUNTER", inline, (*Function).destroyCounters},
	0x773: {"QUERY_Q_COUNTER", 32, (*Function).queryCounters},

	0x800: {"ALLOC_PD", inline, makes(kindDomain)},
	0x801: {"DEALLOC_PD", inline, unmakes(kindDomain)},
	0x802: {"ALLOC_UAR", inline, makes(kindUAR)},
	0x803: {"DEALLOC_UAR", inline, unmakes(kindUAR)},
	0x805: {"ACCESS_REG", inline, (*Function).accessRegister},
	0x806: {"ATTACH_TO_MCG", 32, (*Function).joinGroup},
	0x807: {"DETACH_FROM_MCG", 32, (*Function).leaveGroup},
	0x80e: {"ALLOC_XRCD", inline, makes(kindSharing)},
	0x80f: {"DEALLOC_XRCD", inline, unmakes(kindSharing)},
	0x816: {"ALLOC_TRANSPORT_DOMAIN", inline, makes(kindTransport)},
	0x817: {"DEALLOC_TRANSPORT_DOMAIN", inline, unmakes(kindTransport)},
	0x829: {"SET_L2_TABLE_ENTRY", 40, done}, // the port's own table of addresses: its functions' lists have the same
	0x82b: {"DELETE_L2_TABLE_ENTRY", 24, done},

	0x900: {"CREATE_TIR", workContext + tirSize, (*Function).createTIR},
	0x901: {"MODIFY_TIR", workContext + tirSize, (*Function).modifyTIR},
	0x902: {"DESTROY_TIR", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.TIRs, numberIn(in)) }},
	0x904: {"CREATE_SQ", pageList, (*Function).createSQ},
	0x905: {"MODIFY_SQ", pageList, func(f *Function, in, _ []byte) status { return f.modifyWork(in, f.state.SQs[numberIn(in)]) }},
	0x906: {"DESTROY_SQ", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.SQs, numberIn(in)) }},
	0x907: {"QUERY_SQ", inline, func(f *Function, in, out []byte) status { return queryWork(out, f.state.SQs[numberIn(in)]) }},
	0x908: {"CREATE_RQ", pageList, (*Function).createRQ},
	0x909: {"MODIFY_RQ", pageList, func(f *Function, in, _ []byte) status { return f.modifyWork(in, f.state.RQs[numberIn(in)]) }},
	0x90a: {"DESTROY_RQ", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.RQs, numberIn(in)) }},
	0x90b: {"QUERY_RQ", inline, func(f *Function, in, out []byte) status { return queryWork(out, f.state.RQs[numberIn(in)]) }},
	0x90c: {"CREATE_RMP", pageList, createShared(false)},
	0x90d: {"MODIFY_RMP", inline, limitShared(false)},
	0x90e: {"DESTROY_RMP", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.Shared, numberIn(in)) }},
	0x90f: {"QUERY_RMP", inline, (*Function).queryShared},
	0x912: {"CREATE_TIS", inline, makes(kindTIS)},
	0x913: {"MODIFY_TIS", inline, done}, // only of priorities and bonded ports, of which there is one each
	0x914: {"DESTROY_TIS", inline, unmakes(kindTIS)},
	0x916: {"CREATE_RQT", pageList, setRQT(true)},
	0x917: {"MODIFY_RQT", pageList, setRQT(false)},
	0x918: {"DESTROY_RQT", inline, func(f *Function, in, _ []byte) status { return destroy(f.state.RQTs, numberIn(in)) }},

	0x92f: {"SET_FLOW_TABLE_ROOT", 64, (*Function).setRoot},
	0x930: {"CREATE_FLOW_TABLE", 64, (*Function).createTable},
	0x931: {"DESTROY_FLOW_TABLE", 64, (*Function).destroyTable},
	0x933: {"CREATE_FLOW_GROUP", 1024, (*Function).createGroup},
	0x934: {"DESTROY_FLOW_GROUP", 64, (*Function).destroyGroup},
	0x936: {"SET_FLOW_TABLE_ENTRY", entryDestinations, (*Function).setEntry},
	0x938: {"DELETE_FLOW_TABLE_ENTRY", 64, (*Function).deleteEntry},
	0x93c: {"MODIFY_FLOW_TABLE", 64, (*Function).modifyTable},
}

func (f *Function) enable(in, _ []byte) status {
	if int(be.Uint16(in[10:])) > f.nic.VFs {
		return badParameter
	}
	return ok
}

const vendorOUI = 0x0002c9

func (f *Function) adapter(_, out []byte) status {
	const vendorSpecific, psid = 46, 256
	vendor := bits.Field{At: 328, Size: 24}
	if len(out) >= psid+16 {
		vendor.Put(out, vendorOUI)
		copy(out[vendorSpecific:], []byte{0x15, 0xb3})
		copy(out[psid:psid+16], f.nic.PSID)
	}
	return ok
}

// The physical function asks for pages as a real one does, if for fewer: first to get going, and then to start.
const bootPages, startPages = 4, 32

func (f *Function) queryPages(in, out []byte) status {
	const boot, start = 1, 2
	want := 0
	switch operation(in) {
	case boot:
		want = bootPages
	case start:
		want = bootPages + startPages
	}
	if f.physical() {
		be.PutUint32(out[12:], uint32(max(want-len(f.state.Pages), 0)))
	}
	return ok
}

func (f *Function) managePages(in, out []byte) status {
	const cannotGive, give, take = 0, 1, 2
	count, pages := int(be.Uint32(in[12:])), &f.state.Pages
	switch operation(in) {
	case cannotGive:
	case give:
		if count > (len(in)-inline)/8 {
			return badInputLength
		}
		if len(*pages)+count > bootPages+startPages {
			return limitExceeded
		}
		for i := range count {
			*pages = append(*pages, be.Uint64(in[inline+8*i:]))
		}
	case take:
		count = min(count, len(*pages), (len(out)-inline)/8)
		be.PutUint32(out[8:], uint32(count))
		for i, page := range (*pages)[:count] {
			be.PutUint64(out[inline+8*i:], page)
		}
		*pages = (*pages)[count:]
	default:
		return badParameter
	}
	return ok
}

func (f *Function) queryInterface(_, out []byte) status {
	const zeroAndOne = 3
	be.PutUint16(out[10:], f.state.Interface)
	bits.Field{At: 864, Size: 32}.Put(out, zeroAndOne)
	return ok
}

func (f *Function) setInterface(in, _ []byte) status {
	v := be.Uint16(in[10:])
	if v > 1 {
		return badParameter
	}
	f.state.Interface = v
	return ok
}

func (f *Function) accessRegister(in, out []byte) status {
	const write = 0
	data := make([]byte, max(len(in), len(out))-inline)
	copy(data, in[inline:])
	defer func() { copy(out[inline:], data) }()
	id, set := be.Uint16(in[10:]), operation(in) == write
	if port, known := portRegisters[id]; known {
		s := port.access(f, set, data)
		if s != ok {
			f.nic.Log.Debug("refused", "function", f.number, "register", named(id, port.name))
		}
		return s
	}
	if f.access(id, set, data) != 0 { // which has said so in the log
		return badParameter
	}
	return ok
}
