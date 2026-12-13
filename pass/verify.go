package pass

import (
	"errors"
	"fmt"
	"slices"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
)

// Verify pass validates an avo file.
var Verify = Concat(
	InstructionPass(VerifyMemOperands),
)

// VerifyNoLabelOnPCALIGN rejects a PCALIGN placed directly after a label, so
// that jumps to the label target the PCALIGN itself. The amd64 assembler
// mishandles such jumps: before Go 1.26 it resolves them to the wrong place
// (golang/go#74648), and from Go 1.26 it loops forever if it has to widen any
// branch in the function. Emit the PCALIGN before the label instead, so the
// label marks the aligned instruction.
//
// It runs after PruneDanglingLabels, so only labels something jumps to count.
func VerifyNoLabelOnPCALIGN(fn *ir.Function) error {
	var label ir.Label
	for _, n := range fn.Nodes {
		switch n := n.(type) {
		case ir.Label:
			label = n
		case *ir.Instruction:
			if n.Opcode == "PCALIGN" && label != "" {
				return fmt.Errorf("function %s: label %s is directly on a PCALIGN; emit the PCALIGN before the label", fn.Name, label)
			}
			label = ""
		}
	}
	return nil
}

// VerifyCalls rejects a virtual register that holds a value across a CALL. The
// callee may overwrite the register: ABI0 preserves none but the stack and base
// pointers. A callee with a convention of its own does not help, since the author
// cannot know which register avo allocates. So the value has to be kept in memory.
//
// Physical registers are up to the author, who may know that the callee preserves
// them, or returns a result in them.
//
// It requires liveness.
func VerifyCalls(fn *ir.Function) error {
	for _, i := range fn.Instructions() {
		if i.Opcode != "CALL" {
			continue
		}
		n := 0
		for id := range i.LiveOut {
			// What nothing has written before the call cannot be lost.
			if id.IsVirtual() && i.Defined.Has(id) {
				n++
			}
		}
		if n > 0 {
			return fmt.Errorf("function %s: CALL %s: %d virtual register(s) hold values needed after the call, which may overwrite them; save them to memory from AllocLocal before it and load them after (see also NoLocalPointers)", fn.Name, i.Operands[0].Asm(), n)
		}
	}
	return nil
}

// VerifyMemOperands checks the instruction's memory operands.
func VerifyMemOperands(i *ir.Instruction) error {
	for _, op := range i.Operands {
		m, ok := op.(operand.Mem)
		if !ok {
			continue
		}

		if m.Base == nil && !(operand.IsVmx(m) || operand.IsVmy(m) || operand.IsVmz(m)) {
			return errors.New("bad memory operand: missing base register")
		}

		if m.Index != nil && m.Scale == 0 {
			return errors.New("bad memory operand: index register with scale 0")
		}
	}
	return nil
}

// VerifyLocalPointers rejects functions with locals that use CALL, but do not
// declare that the locals hold no pointers. The program would crash if the stack
// grew or the garbage collector ran during the call.
//
// Calls of functions in this file that are NOSPLIT, and call nothing themselves,
// are fine.
func VerifyLocalPointers(f *ir.File) error {
	leaf := map[string]bool{}
	for _, fn := range f.Functions() {
		name := symbolName(fn.Name)
		other, shared := leaf[name] // by an internal function
		leaf[name] = fn.Attributes.NOSPLIT() && !slices.ContainsFunc(fn.Instructions(), callsOrJumps) && (other || !shared)
	}
	for _, fn := range f.Functions() {
		if fn.LocalSize == 0 || fn.NoLocalPointers {
			continue
		}
		for _, i := range fn.Instructions() {
			if isCall(i) && !leaf[callee(i)] {
				return fmt.Errorf("function %s: CALL %s: the program may crash during the call, because it does not know whether memory from AllocLocal holds pointers; if it holds none, use NoLocalPointers", fn.Name, i.Operands[0].Asm())
			}
		}
	}
	return nil
}
