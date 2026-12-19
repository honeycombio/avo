package pass

import (
	"fmt"
	"slices"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/reg"
)

// passRegisters sets the registers that each call, tail call and return of fn may
// pass to another function. Assembly functions can take arguments and return
// results in registers, but avo only knows of those that fn uses: all that it
// wrote to, or that had a value it needed on entry. Only internal functions return
// anything in registers, as Go expects results in memory.
//
// The author can declare that there are no such arguments. That does not cover the
// results of fn itself.
//
// It requires liveness.
func passRegisters(fn *ir.Function) {
	is := fn.Instructions()
	if len(is) == 0 {
		return
	}
	// Generators also remove the dot from the names of functions in the output.
	internal := fn.IsInternal || strings.HasSuffix(fn.Name, "<>")
	entry := physical(is[0].LiveIn)
	for _, i := range is {
		i.Passed = nil
		arguments := callsOrJumps(i) && !fn.NoRegisterArguments
		results := i.IsTerminal && !i.IsTailCall() && internal
		if arguments || results {
			i.Passed = physical(i.Defined)
			i.Passed.Update(entry)
		}
	}
}

// PreserveForCallers adds to the returns and tail calls of each function of f the
// physical registers that a function of f which calls it may still need afterwards:
// those that are live after the CALL, or passed to another function later. The
// author may know that the callee does not write to them, but not that avo leaves
// them alone when it allocates the callee's virtual registers. So, unless the callee
// writes to one itself, it is passed back to the caller unchanged.
//
// A function that the callee jumps to returns to the same caller, so it must keep
// them too. This runs until nothing changes, as what a caller needs after a call can
// depend on what its own callers need.
//
// It requires liveness.
func PreserveForCallers(f *ir.File) error {
	functions := map[string]*ir.Function{}
	for _, fn := range f.Functions() {
		functions[symbolName(fn.Name)] = fn
	}
	needed := map[*ir.Function]reg.MaskSet{}
	for changes := true; changes; {
		changes = false
		for _, fn := range f.Functions() {
			for g, s := range keptFor(fn, functions, needed[fn]) {
				changes = preserve(g, s, needed) || changes
			}
		}
	}
	return nil
}

// keptFor returns, for each function of the file that fn calls or jumps to, the
// physical registers that it must leave as they are: those that fn needs after a
// CALL to it, and those that the callers of fn need, which it jumps to with.
func keptFor(fn *ir.Function, functions map[string]*ir.Function, needed reg.MaskSet) map[*ir.Function]reg.MaskSet {
	after := passedAfter(fn)
	kept := map[*ir.Function]reg.MaskSet{}
	for _, i := range fn.Instructions() {
		if !callsOrJumps(i) {
			continue
		}
		g := functions[callee(i)]
		if g == nil {
			continue
		}
		if kept[g] == nil {
			kept[g] = reg.NewEmptyMaskSet()
		}
		if isCall(i) {
			kept[g].Update(physical(i.LiveOut))
			kept[g].Update(after[i])
		} else if needed != nil {
			kept[g].Update(needed)
		}
	}
	return kept
}

// preserve adds s to the registers that g must leave as they are, and to those its
// returns and tail calls pass. It reports whether there are more of them.
func preserve(g *ir.Function, s reg.MaskSet, needed map[*ir.Function]reg.MaskSet) bool {
	if needed[g] == nil {
		needed[g] = reg.NewEmptyMaskSet()
	}
	if !needed[g].Update(s) {
		return false
	}
	for _, i := range g.Instructions() {
		if !i.IsTerminal {
			continue
		}
		if i.Passed == nil {
			i.Passed = reg.NewEmptyMaskSet()
		}
		i.Passed.Update(needed[g])
	}
	return true
}

// VerifyNoRegisterArguments rejects functions that declare that those they call take
// no arguments in registers, if one in the same file does.
//
// It requires liveness.
func VerifyNoRegisterArguments(f *ir.File) error {
	arguments := map[string][]string{}
	for _, fn := range f.Functions() {
		if is := fn.Instructions(); len(is) > 0 {
			arguments[symbolName(fn.Name)] = allocatable(is[0].LiveIn)
		}
	}
	for _, fn := range f.Functions() {
		if !fn.NoRegisterArguments {
			continue
		}
		for _, i := range fn.Instructions() {
			if !callsOrJumps(i) {
				continue
			}
			if rs := arguments[callee(i)]; len(rs) > 0 {
				return fmt.Errorf("function %s: NoRegisterArguments: %s reads %s, which it has not written to", fn.Name, i.Operands[0].Asm(), strings.Join(rs, ", "))
			}
		}
	}
	return nil
}

// allocatable returns the names of the physical registers in s that virtual ones can
// be allocated to in functions with a CALL, in order.
func allocatable(s reg.MaskSet) []string {
	var ids []reg.ID
	for id := range physical(s) {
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

// passedAfter returns, for each instruction, the registers that hold values after
// it which are passed to another function later. AllocateRegisters must not give
// them to virtual registers.
//
// This is separate from liveness since it is only a possibility. The value may also
// be of no use any more, and then it is fine for a call to overwrite it.
func passedAfter(fn *ir.Function) map[*ir.Instruction]reg.MaskSet {
	is := fn.Instructions()
	before, after := map[*ir.Instruction]reg.MaskSet{}, map[*ir.Instruction]reg.MaskSet{}
	for _, i := range is {
		before[i], after[i] = i.Passed.Clone(), reg.NewEmptyMaskSet()
	}
	for changes := true; changes; {
		changes = false
		for n := len(is) - 1; n >= 0; n-- {
			i := is[n]
			for _, s := range i.Succ {
				if s != nil {
					changes = after[i].Update(before[s]) || changes
				}
			}
			written := reg.NewMaskSetFromRegisters(i.OutputRegisters())
			changes = before[i].Update(after[i].Difference(written)) || changes
		}
	}
	return after
}

// physical returns the physical registers in s.
func physical(s reg.MaskSet) reg.MaskSet {
	p := reg.NewEmptyMaskSet()
	for id, mask := range s {
		if id.IsPhysical() {
			p.Add(id, mask)
		}
	}
	return p
}
