// SPDX-License-Identifier: Apache-2.0

package steering

import (
	"cmp"
	"errors"
	"slices"
)

// The kinds of tables that there are here.
const (
	Receive = 0 // of a function
	Switch  = 4 // between functions
)

// Destination is where an entry sends a frame.
type Destination struct {
	Kind byte
	ID   uint32
}

// The kinds of destinations.
const (
	ToPort   = 0 // a virtual port
	ToTable  = 1
	ToTIR    = 2
	ToUplink = 8
)

// Actions of an entry.
const (
	Allow   = 1
	Drop    = 2
	Forward = 4
)

// Group is a range of a table whose entries look at the same fields.
type Group struct {
	From, To uint32
	Mask     Key
}

// Entry is a rule.
type Entry struct {
	Index, Group uint32
	Value        Key
	Action       uint16
	Tag          uint32
	To           []Destination
}

// Table is a flow table. The entry with the lowest index that fits counts.
type Table struct {
	Kind    byte
	Size    uint32
	Miss    uint32 // the table that goes on where no entry fits
	HasMiss bool
	Groups  map[uint32]Group
	Entries []Entry // by index
}

// Tables are those of a function.
type Tables struct {
	Tables map[uint32]*Table
	Roots  map[byte]uint32
	Next   uint32
}

// What can be wrong with a request.
var (
	ErrUnknown = errors.New("no such table, group or entry")
	ErrRange   = errors.New("out of the table or the group")
	ErrLimit   = errors.New("too many")
)

// Limits that a driver is told, as logarithms.
const (
	LogTables  = 10
	LogEntries = 16
)

const (
	maxTables  = 1 << LogTables
	maxEntries = 1 << LogEntries
	maxNumber  = 1<<24 - 1 // that commands have room for
	maxSteps   = 1 << 6    // of a frame, as tables can be made to lead in circles
)

// Limits of all tables together, for they are kept here.
const (
	maxAllGroups       = 1 << 14
	maxAllEntries      = 1 << 17
	maxAllDestinations = 1 << 18
)

// number gives one that is free among tables, or the groups of one.
func number[T any](t *Tables, taken map[uint32]T) uint32 {
	for {
		t.Next = t.Next%maxNumber + 1
		if _, is := taken[t.Next]; !is {
			return t.Next
		}
	}
}

// Create makes a table.
func (t *Tables) Create(kind byte, size uint32) (uint32, *Table, error) {
	if len(t.Tables) >= maxTables || size > maxEntries {
		return 0, nil, ErrLimit
	}
	if t.Tables == nil {
		t.Tables = map[uint32]*Table{}
	}
	id, table := number(t, t.Tables), &Table{Kind: kind, Size: size}
	t.Tables[id] = table
	return id, table, nil
}

// Table gives one.
func (t *Tables) Table(kind byte, id uint32) (*Table, error) {
	table := t.Tables[id]
	if table == nil || table.Kind != kind {
		return nil, ErrUnknown
	}
	return table, nil
}

// Destroy takes a table away.
func (t *Tables) Destroy(kind byte, id uint32) error {
	if _, err := t.Table(kind, id); err != nil {
		return err
	}
	delete(t.Tables, id)
	if t.Roots[kind] == id {
		delete(t.Roots, kind)
	}
	return nil
}

// SetRoot has frames start at a table.
func (t *Tables) SetRoot(kind byte, id uint32) error {
	if _, err := t.Table(kind, id); err != nil {
		return err
	}
	if t.Roots == nil {
		t.Roots = map[byte]uint32{}
	}
	t.Roots[kind] = id
	return nil
}

// AddGroup makes a group in a table.
func (t *Tables) AddGroup(table *Table, g Group) (uint32, error) {
	if g.From > g.To || g.To >= table.Size {
		return 0, ErrRange
	}
	all := 0
	for _, other := range t.Tables {
		all += len(other.Groups)
	}
	if len(table.Groups) >= maxTables || all >= maxAllGroups {
		return 0, ErrLimit
	}
	id := number(t, table.Groups)
	if table.Groups == nil {
		table.Groups = map[uint32]Group{}
	}
	table.Groups[id] = g
	return id, nil
}

// RemoveGroup takes a group away, and its entries.
func (t *Table) RemoveGroup(id uint32) error {
	if _, ok := t.Groups[id]; !ok {
		return ErrUnknown
	}
	delete(t.Groups, id)
	t.Entries = slices.DeleteFunc(t.Entries, func(e Entry) bool { return e.Group == id })
	return nil
}

func (t *Table) find(index uint32) (int, bool) {
	return slices.BinarySearchFunc(t.Entries, index, func(e Entry, index uint32) int { return cmp.Compare(e.Index, index) })
}

// Set puts an entry in its place in a table, or changes the one that is there.
func (t *Tables) Set(table *Table, e Entry) error {
	g, ok := table.Groups[e.Group]
	if !ok {
		return ErrUnknown
	}
	if e.Index < g.From || e.Index > g.To {
		return ErrRange
	}
	e.Value = e.Value.within(&g.Mask)
	i, there := table.find(e.Index)
	entries, destinations := t.all()
	if there {
		entries, destinations = entries-1, destinations-len(table.Entries[i].To)
	}
	if entries >= maxAllEntries || destinations+len(e.To) > maxAllDestinations {
		return ErrLimit
	}
	if there {
		table.Entries[i] = e
	} else {
		table.Entries = slices.Insert(table.Entries, i, e)
	}
	return nil
}

// all counts what the tables have together. It takes no longer than a frame does that fits none of them.
func (t *Tables) all() (entries, destinations int) {
	for _, table := range t.Tables {
		entries += len(table.Entries)
		for i := range table.Entries {
			destinations += len(table.Entries[i].To)
		}
	}
	return entries, destinations
}

// Remove takes an entry away.
func (t *Table) Remove(index uint32) error {
	i, there := t.find(index)
	if !there {
		return ErrUnknown
	}
	t.Entries = slices.Delete(t.Entries, i, i+1)
	return nil
}

func (t *Table) match(k *Key) *Entry {
	var group uint32
	var masked Key
	for i := range t.Entries {
		e := &t.Entries[i]
		if e.Group != group {
			mask := t.Groups[e.Group].Mask
			group, masked = e.Group, k.within(&mask)
		}
		if masked == e.Value {
			return e
		}
	}
	return nil
}

// Result is where a frame goes in the end.
type Result struct {
	To      []Destination // ports and TIRs
	Tag     uint32
	Dropped bool // by an entry, and not for want of one; where it goes besides it goes nevertheless
}

// Run takes a frame through the tables of a kind. It is false if there are none.
func (t *Tables) Run(kind byte, k Key) (r Result, there bool) {
	id, there := t.Roots[kind]
	if there {
		steps := maxSteps
		t.run(id, &k, &r, &steps)
	}
	return r, there
}

func (t *Tables) run(id uint32, k *Key, r *Result, steps *int) {
	for *steps > 0 {
		*steps--
		table := t.Tables[id]
		if table == nil {
			return
		}
		e := table.match(k)
		switch {
		case e == nil && !table.HasMiss:
			return
		case e == nil:
			id = table.Miss
			continue
		case e.Action&Drop != 0:
			r.Dropped = true
			return
		}
		if e.Tag != 0 {
			r.Tag = e.Tag
		}
		for _, d := range e.To {
			switch {
			case d.Kind == ToTable:
				t.run(d.ID, k, r, steps)
			case !slices.Contains(r.To, d):
				r.To = append(r.To, d)
			}
		}
		return
	}
}
