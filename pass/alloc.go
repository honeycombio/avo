package pass

import (
	"errors"
	"math"
	"slices"
	"sort"

	"github.com/honeycombio/avo/reg"
)

// edge is an edge of the interference graph, indicating that registers X and Y
// must be in non-conflicting registers.
type edge struct {
	X, Y reg.ID
}

// Allocator is a graph-coloring register allocator.
type Allocator struct {
	registers  []reg.ID
	priority   map[reg.ID]int
	allocation reg.Allocation
	edges      []edge
	possible   map[reg.ID][]reg.ID
}

// NewAllocator builds an allocator for the given physical registers.
func NewAllocator(rs []reg.Physical) (*Allocator, error) {
	// Set of IDs, excluding restricted registers.
	idset := map[reg.ID]bool{}
	for _, r := range rs {
		if (r.Info() & reg.Restricted) != 0 {
			continue
		}
		idset[r.ID()] = true
	}

	if len(idset) == 0 {
		return nil, errors.New("no allocatable registers")
	}

	// Produce slice of unique register IDs.
	var ids []reg.ID
	for id := range idset {
		ids = append(ids, id)
	}

	a := &Allocator{
		registers:  ids,
		priority:   map[reg.ID]int{},
		allocation: reg.NewEmptyAllocation(),
		possible:   map[reg.ID][]reg.ID{},
	}
	a.sortregisters()

	return a, nil
}

// NewAllocatorForKind builds an allocator for the given kind of registers.
func NewAllocatorForKind(k reg.Kind) (*Allocator, error) {
	f := reg.FamilyOfKind(k)
	if f == nil {
		return nil, errors.New("unknown register family")
	}
	return NewAllocator(f.Registers())
}

// SetPriority sets the priority of the given regiser to p. Higher priority
// registers are preferred in allocations. By default all registers have 0
// priority. Priority will only apply to subsequent Add() calls, therefore
// typically all SetPriority calls should happen at allocator initialization.
func (a *Allocator) SetPriority(id reg.ID, p int) {
	a.priority[id] = p
	a.sortregisters()
}

// sortregisters sorts the list of available registers: higher priority first,
// falling back to sorting by ID.
func (a *Allocator) sortregisters() {
	sort.Slice(a.registers, func(i, j int) bool {
		ri, rj := a.registers[i], a.registers[j]
		pi, pj := a.priority[ri], a.priority[rj]
		return (pi > pj) || (pi == pj && ri < rj)
	})
}

// AddInterferenceSet records that r interferes with every register in s. Convenience wrapper around AddInterference.
func (a *Allocator) AddInterferenceSet(r reg.Register, s reg.MaskSet) {
	for id, mask := range s {
		if (r.Mask() & mask) != 0 {
			a.AddInterference(r.ID(), id)
		}
	}
}

// AddInterference records that x and y must be assigned to non-conflicting physical registers.
func (a *Allocator) AddInterference(x, y reg.ID) {
	a.Add(x)
	a.Add(y)
	a.edges = append(a.edges, edge{X: x, Y: y})
}

// Add adds a register to be allocated. Does nothing if the register has already been added.
func (a *Allocator) Add(v reg.ID) {
	if !v.IsVirtual() {
		return
	}
	if _, found := a.possible[v]; found {
		return
	}
	a.possible[v] = a.possibleregisters(v)
}

// Allocate allocates physical registers.
func (a *Allocator) Allocate() (reg.Allocation, error) {
	// Apply fixed constraints first. Index the rest in both directions,
	// preserving edge order so either endpoint can be allocated first.
	neighbors := map[reg.ID][]reg.ID{}
	for _, e := range a.edges {
		x := a.allocation.LookupDefault(e.X)
		y := a.allocation.LookupDefault(e.Y)
		switch {
		case x.IsVirtual() && y.IsVirtual():
			neighbors[e.X] = append(neighbors[e.X], e.Y)
			neighbors[e.Y] = append(neighbors[e.Y], e.X)
		case x.IsPhysical() && y.IsPhysical():
			if x == y {
				return nil, errors.New("impossible register allocation")
			}
		case x.IsPhysical():
			a.discardconflicting(y, x)
		default:
			a.discardconflicting(x, y)
		}
	}

	for len(a.possible) > 0 {
		v := a.mostrestricted()
		if err := a.alloc(v); err != nil {
			a.keepPending(0)
			return nil, err
		}
		// Only edges incident to v can have changed. An already physical
		// neighbor was dealt with when it was assigned.
		for _, w := range neighbors[v] {
			if w == v {
				a.keepPending(v)
				return nil, errors.New("impossible register allocation")
			}
			if u := a.allocation.LookupDefault(w); u.IsVirtual() {
				a.discardconflicting(u, a.allocation[v])
			}
		}
	}
	a.keepPending(0)
	return a.allocation, nil
}

// keepPending keeps unresolved edges for the next Allocate call. On a self-conflict,
// retain the edges as they stood before the last assignment.
func (a *Allocator) keepPending(last reg.ID) {
	unresolved := func(v reg.ID) bool {
		return (last.IsVirtual() && v == last) || a.allocation.LookupDefault(v).IsVirtual()
	}
	var rem []edge
	for _, e := range a.edges {
		if unresolved(e.X) && unresolved(e.Y) {
			rem = append(rem, e)
		}
	}
	a.edges = rem
}

// mostrestricted returns the virtual register with the least possibilities.
func (a *Allocator) mostrestricted() reg.ID {
	n := int(math.MaxInt32)
	var v reg.ID
	for w, p := range a.possible {
		// On a tie, choose the smallest ID in numeric order. This avoids
		// non-deterministic allocations due to map iteration order.
		if len(p) < n || (len(p) == n && w < v) {
			n = len(p)
			v = w
		}
	}
	return v
}

// discardconflicting removes p from v's list of possible registers.
func (a *Allocator) discardconflicting(v, p reg.ID) {
	ps := a.possible[v]
	if i := slices.Index(ps, p); i >= 0 {
		// Add gives each virtual register its own list in priority order.
		ps = slices.Delete(ps, i, i+1)
		// Don't retain a large backing array if allocation fails.
		if len(ps) <= cap(ps)/2 {
			ps = slices.Clone(ps)
		}
	}
	a.possible[v] = ps
}

// alloc attempts to allocate a register to v.
func (a *Allocator) alloc(v reg.ID) error {
	ps := a.possible[v]
	if len(ps) == 0 {
		return errors.New("failed to allocate registers")
	}
	p := ps[0]
	a.allocation[v] = p
	delete(a.possible, v)
	return nil
}

// possibleregisters returns all allocate-able registers for the given virtual.
func (a *Allocator) possibleregisters(v reg.ID) []reg.ID {
	return filterregisters(a.registers, func(r reg.ID) bool {
		return v.Kind() == r.Kind()
	})
}

func filterregisters(in []reg.ID, predicate func(reg.ID) bool) []reg.ID {
	var rs []reg.ID
	for _, r := range in {
		if predicate(r) {
			rs = append(rs, r)
		}
	}
	return rs
}
