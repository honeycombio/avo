package pass

import (
	"fmt"
	"strings"

	"github.com/honeycombio/avo/internal/call"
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
	entry := call.Physical(is[0].LiveIn)
	for _, i := range is {
		i.Passed = nil
		arguments := call.CallsOrJumps(i) && !fn.NoRegisterArguments
		results := i.IsTerminal && !i.IsTailCall() && internal
		if arguments || results {
			i.Passed = call.Physical(i.Defined)
			i.Passed.Update(entry)
		}
	}
}

// VerifyNoRegisterArguments rejects functions that declare that those they call take
// no arguments in registers, if one in the same file does.
//
// It requires liveness.
func VerifyNoRegisterArguments(f *ir.File) error {
	arguments := map[functionName][]string{}
	for _, fn := range f.Functions() {
		if is := fn.Instructions(); len(is) > 0 {
			arguments[nameOf(fn)] = call.Allocatable(is[0].LiveIn)
		}
	}
	for _, fn := range f.Functions() {
		if !fn.NoRegisterArguments {
			continue
		}
		for _, i := range fn.Instructions() {
			if !call.CallsOrJumps(i) {
				continue
			}
			if rs := callee(arguments, i); len(rs) > 0 {
				return fmt.Errorf("function %s: NoRegisterArguments: %s reads %s, which it has not written to", fn.Name, i.Operands[0].Asm(), strings.Join(rs, ", "))
			}
		}
	}
	return nil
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
