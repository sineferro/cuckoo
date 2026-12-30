// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"errors"
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/steering"
)

const (
	entryDestinations = 832 // where they start in the command that sets an entry
	logDestinations   = 8
)

func refusal(err error) status {
	switch {
	case err == nil:
		return ok
	case errors.Is(err, steering.ErrUnknown):
		return badIndex
	case errors.Is(err, steering.ErrLimit):
		return noResources
	}
	return badParameter
}

// steered finds what a command about flow tables is about. The table is nil where there is none of that number.
func (f *Function) steered(in []byte) (tables *steering.Tables, kind byte, id uint32, table *steering.Table) {
	kind, id = in[16], be.Uint32(in[20:])&indexMask
	if kind != steering.Receive && (kind != steering.Switch || !f.physical()) {
		return nil, kind, id, nil
	}
	tables = &f.state.Steering
	table, _ = tables.Table(kind, id)
	return tables, kind, id, table
}

func (f *Function) setRoot(in, _ []byte) status {
	tables, kind, id, table := f.steered(in)
	if table == nil || operation(in) != 0 {
		return badParameter
	}
	return refusal(tables.SetRoot(kind, id))
}

func missOf(in []byte, t *steering.Table) {
	const forward = 1
	t.HasMiss, t.Miss = in[24]&0xf == forward, be.Uint32(in[28:])&indexMask
}

func (f *Function) createTable(in, out []byte) status {
	tables, kind, _, _ := f.steered(in)
	if tables == nil || operation(in) != 0 || in[27] > steering.LogEntries {
		return badParameter
	}
	id, table, err := tables.Create(kind, 1<<in[27])
	if err != nil {
		return refusal(err)
	}
	missOf(in, table)
	be.PutUint32(out[8:], id)
	return ok
}

func (f *Function) modifyTable(in, _ []byte) status {
	const miss = 1
	_, _, _, table := f.steered(in)
	if table == nil || be.Uint16(in[14:]) != miss {
		return badParameter
	}
	missOf(in, table)
	return ok
}

func (f *Function) destroyTable(in, _ []byte) status {
	tables, kind, id, _ := f.steered(in)
	if tables == nil {
		return badParameter
	}
	return refusal(tables.Destroy(kind, id))
}

func (f *Function) createGroup(in, out []byte) status {
	const outer, misc, criteria, headers = 1, 2, 64, 64
	tables, _, _, table := f.steered(in)
	which := in[63]
	if table == nil || which&^(outer|misc) != 0 || in[17]&0xf != 0 {
		return badParameter
	}
	mask := append([]byte(nil), in[criteria:][:2*headers]...)
	if which&outer == 0 {
		clear(mask[:headers])
	}
	if which&misc == 0 {
		clear(mask[headers:])
	}
	group := steering.Group{From: be.Uint32(in[28:]), To: be.Uint32(in[36:]), Mask: steering.MakeKey(mask)}
	if !group.Mask.Within(&steering.Known) {
		return badParameter
	}
	id, err := tables.AddGroup(table, group)
	be.PutUint32(out[8:], id)
	return refusal(err)
}

func (f *Function) destroyGroup(in, _ []byte) status {
	_, _, _, table := f.steered(in)
	if table == nil {
		return badParameter
	}
	return refusal(table.RemoveGroup(be.Uint32(in[24:])))
}

func (f *Function) setEntry(in, _ []byte) status {
	const context, value = 64, 128
	tables, _, _, table := f.steered(in)
	c := in[context:]
	count := int(be.Uint32(c[16:]) & indexMask)
	e := steering.Entry{
		Index: be.Uint32(in[32:]), Group: be.Uint32(c[4:]), Tag: be.Uint32(c[8:]) & indexMask, Action: be.Uint16(c[14:]),
		Value: steering.MakeKey(in[value:]),
	}
	const known = steering.Allow | steering.Drop | steering.Forward
	if table == nil || e.Action&^known != 0 || c[16]>>7 != 0 || count > 1<<logDestinations {
		return badParameter
	}
	if len(in) < entryDestinations+8*count {
		return badInputLength
	}
	for i := range count {
		d := be.Uint32(in[entryDestinations+8*i:])
		to := steering.Destination{Kind: byte(d >> 24), ID: d & indexMask}
		switch to.Kind {
		case steering.ToPort, steering.ToTable, steering.ToTIR, steering.ToUplink:
		default:
			return badParameter
		}
		e.To = append(e.To, to)
	}
	return refusal(tables.Set(table, e))
}

func (f *Function) deleteEntry(in, _ []byte) status {
	_, _, _, table := f.steered(in)
	if table == nil {
		return badParameter
	}
	return refusal(table.Remove(be.Uint32(in[32:])))
}

// Fields of a transport interface of the receiving side, which leads to a queue or to a table of them.
var (
	tirKind      = bits.Field{At: 32, Size: 4}
	tirQueue     = bits.Field{At: 232, Size: 24}
	tirSymmetric = bits.Field{At: 256, Size: 1}
	tirTable     = bits.Field{At: 264, Size: 24}
	tirHash      = bits.Field{At: 288, Size: 4}
	tirLoops     = bits.Field{At: 294, Size: 2} // it wants the function's own frames
	tirFields    = bits.Field{At: 642, Size: 30}
)

const (
	tirSize   = 240
	tirSecret = 40
	tirChosen = 80 // where the hash's fields are

	direct, indirect = 0, 1
	toeplitz         = 2
)

func (f *Function) checkTIR(c []byte) status {
	switch tirKind.Get(c) {
	case direct:
		return ok
	case indirect:
		// The other functions are only used by drivers to say that there is nothing to choose.
		if f.state.RQTs[uint32(tirTable.Get(c))] != nil && (tirHash.Get(c) == toeplitz || tirFields.Get(c) == 0) {
			return ok
		}
	}
	return badParameter
}

// receiver is as the driver has written it.
type receiver []byte

func (r receiver) sound() bool { return len(r) == tirSize }

func (f *Function) createTIR(in, out []byte) status {
	c := in[workContext:][:tirSize]
	if s := f.checkTIR(c); s != ok {
		return s
	}
	n, s := add(&f.state, f.state.TIRs, queuesOfAKind, slices.Clone(c))
	be.PutUint32(out[8:], n)
	return s
}

func (f *Function) modifyTIR(in, _ []byte) status {
	const hash, loops = 1 << 2, 1 << 4
	old, there := f.state.TIRs[numberIn(in)]
	if !there {
		return badIndex
	}
	mask, c, now := be.Uint64(in[16:]), in[workContext:][:tirSize], append([]byte(nil), old...)
	if mask&hash != 0 {
		copy(now[tirSecret-8:tirChosen+4], c[tirSecret-8:])
		tirTable.Put(now, tirTable.Get(old)) // these are beside what changes
		tirLoops.Put(now, tirLoops.Get(old))
		if s := f.checkTIR(now); s != ok {
			return s
		}
	}
	if mask&loops != 0 {
		tirLoops.Put(now, tirLoops.Get(c))
	}
	f.state.TIRs[numberIn(in)] = now
	return ok
}

// hearsItself tells if a frame of the function is for its own address, and it has asked for those, as in its self-test.
func (f *Function) hearsItself(frame []byte) bool {
	own := f.state.Vport.Lists[unicast]
	for ; len(own) >= 8 && string(own[2:8]) != string(frame[:min(6, len(frame))]); own = own[8:] {
	}
	if len(own) < 8 {
		return false
	}
	for _, c := range f.state.TIRs {
		if tirLoops.Get(c)&1 != 0 {
			return true
		}
	}
	return false
}

// setRQT makes a table of receive queues, or changes one.
func setRQT(create bool) func(f *Function, in, out []byte) status {
	return func(f *Function, in, out []byte) status { return f.setRQT(create, in, out) }
}

func (f *Function) setRQT(create bool, in, out []byte) status {
	size := int(be.Uint16(in[workContext+26:]))
	if size == 0 || size > 1<<logTable {
		return badParameter
	}
	if len(in) < pageList+4*size {
		return badInputLength
	}
	table := make([]uint32, size)
	for i := range table {
		table[i] = be.Uint32(in[pageList+4*i:]) & indexMask
	}
	if !create {
		if f.state.RQTs[numberIn(in)] == nil {
			return badIndex
		}
		f.state.RQTs[numberIn(in)] = table
		return ok
	}
	n, s := add(&f.state, f.state.RQTs, queuesOfAKind, table)
	be.PutUint32(out[8:], n)
	return s
}

// queue finds the receive queue for a packet, and the hash that led there.
func (f *Function) queue(tir uint32, p *steering.Packet) (n, hash uint32, known bool) {
	c, there := f.state.TIRs[tir]
	switch {
	case !there:
		return 0, 0, false
	case tirKind.Get(c) == direct:
		return uint32(tirQueue.Get(c)), 0, true
	}
	table := f.state.RQTs[uint32(tirTable.Get(c))]
	if len(table) == 0 {
		return 0, 0, false
	}
	if tirHash.Get(c) != toeplitz {
		return table[0], 0, true
	}
	hash = p.Hash((*[steering.HashKeySize]byte)(c[tirSecret:]), int(tirFields.Get(c)), tirSymmetric.Get(c) != 0)
	return table[hash%uint32(len(table))], hash, true
}
