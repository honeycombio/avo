// Package call describes callees for verification and arm64 lowering.
package call

import (
	"slices"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/reg"
)

// CallsOrJumps reports whether i calls or tail-calls another function.
func CallsOrJumps(i *ir.Instruction) bool { return i.Opcode == "CALL" || i.IsTailCall() }

// NoSplitLeaf reports whether fn is NOSPLIT and calls nothing itself.
func NoSplitLeaf(fn *ir.Function) bool {
	return fn.Attributes.NOSPLIT() && !slices.ContainsFunc(fn.Instructions(), CallsOrJumps)
}

// Allocatable returns the names of the physical registers in s that virtual ones can
// be allocated to in functions with a CALL, in order.
func Allocatable(s reg.MaskSet) []string {
	var ids []reg.ID
	for id := range Physical(s) {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var names []string
	for _, id := range ids {
		f := reg.FamilyOfKind(id.Kind())
		if f == nil {
			continue // a pseudo register
		}
		spec := reg.S64
		if id.Kind() == reg.KindVector {
			spec = reg.S128
		}
		if r := f.Lookup(id.Index(), spec); r != nil && r.Info()&(reg.Restricted|reg.BasePointer) == 0 {
			names = append(names, r.Asm())
		}
	}
	return names
}

// Physical returns the physical registers in s.
func Physical(s reg.MaskSet) reg.MaskSet {
	p := reg.NewEmptyMaskSet()
	for id, mask := range s {
		if id.IsPhysical() {
			p.Add(id, mask)
		}
	}
	return p
}

// SplitTarget splits a symbol into the name that avo has for such a function and
// what follows: "(SB)", perhaps after an ABI and/or a zero offset. It must be of this
// package, or be an internal function, which is local to the file.
func SplitTarget(target string) (name, rest string, ok bool) {
	s, ok := strings.CutPrefix(target, "·")
	if !ok {
		name, rest, ok = strings.Cut(target, "<>")
		return name, rest, ok && (rest == "(SB)" || rest == "+0(SB)")
	}
	end := strings.IndexAny(s, "<+(")
	if end < 0 {
		return "", "", false
	}
	switch rest = s[end:]; rest {
	case "(SB)", "+0(SB)", "<ABI0>(SB)", "<ABI0>+0(SB)":
		return s[:end], rest, true
	}
	return "", "", false
}
