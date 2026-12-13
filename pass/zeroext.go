package pass

import (
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// ReplaceSelfExchanges replaces XCHGL of a virtual register with itself by MOVL. Both
// clear the upper half of the register, unless it is allocated to AX: the encoding
// of XCHGL AX, AX is that of NOP. With AX itself, it remains, as that is likely what
// the author wants.
func ReplaceSelfExchanges(i *ir.Instruction) error {
	if i.Opcode != "XCHGL" || i.Operands[0] != i.Operands[1] {
		return nil
	}
	if r, ok := i.Operands[0].(reg.Virtual); ok {
		i.Opcode = "MOVL"
		i.Inputs = []operand.Op{r}
		i.Outputs = []operand.Op{r}
	}
	return nil
}

// PruneZeroExtendingSelfMoves removes moves such as MOVL AX, AX if they make no
// difference. They clear the upper 32 bits of the register, so that is if those
// are zero already, or if nothing reads them afterwards.
//
// The register allocator often makes such a move out of one between two virtual
// registers. This pass runs between allocation and binding, as it is liveness
// of the virtual registers that tells what is read.
func PruneZeroExtendingSelfMoves(fn *ir.Function) error {
	is := fn.Instructions()
	moves := map[*ir.Instruction]reg.Register{}
	remove := map[*ir.Instruction]bool{}
	for _, i := range is {
		if r, ok := zeroExtendingSelfMove(i, fn.Allocation); ok {
			moves[i] = r
			remove[i] = !upperHalfRead(i)
		}
	}
	if len(moves) == 0 {
		return nil
	}

	// This has to come second and leave out what the first step removes. Of two
	// moves in a row, the second finds the upper half zero, but only as long as
	// the first is there, whose result nothing reads.
	zero := zeroUpperHalves(is, fn.Allocation, remove)
	for i, r := range moves {
		remove[i] = remove[i] || zero[i]&upperHalf(r) != 0
	}

	return removeinstructions(fn, func(i *ir.Instruction) bool { return remove[i] })
}

// zeroExtendingSelfMove returns the physical register that i moves to itself, if
// it is a 32-bit move that does.
func zeroExtendingSelfMove(i *ir.Instruction, a reg.Allocation) (reg.Register, bool) {
	if i.Opcode != "MOVL" || len(i.Operands) != 2 {
		return nil, false
	}
	src, dst := operand.ApplyAllocation(i.Operands[0], a), operand.ApplyAllocation(i.Operands[1], a)
	r, ok := dst.(reg.Register)
	return r, ok && src == dst && r.Kind() == reg.KindGP
}

// upperHalfRead reports whether the upper half of the destination of the 32-bit
// move i may be read afterwards. That is always so for a physical register, as a
// caller or callee written in assembly could.
func upperHalfRead(i *ir.Instruction) bool {
	r, ok := i.Operands[1].(reg.Virtual)
	return !ok || i.LiveOut[r.ID()]&^reg.S32.Mask() != 0
}

// upperHalves is a set of general-purpose registers, by physical index, of which
// it concerns the upper 32 bits.
type upperHalves uint32

const allUpperHalves = ^upperHalves(0)

// upperHalf returns the set of the register that r is, or is a part of. It is
// empty unless that is a general-purpose register.
func upperHalf(r reg.Register) upperHalves {
	p, ok := r.(reg.Physical)
	if !ok || p.Kind() != reg.KindGP {
		return 0
	}
	return 1 << p.PhysicalIndex()
}

// zeroUpperHalves returns the upper halves that are zero before each
// instruction, whichever way it is reached, without the instructions in removed.
func zeroUpperHalves(is []*ir.Instruction, a reg.Allocation, removed map[*ir.Instruction]bool) map[*ir.Instruction]upperHalves {
	// Start from all being zero except on entry, and remove those that are not.
	in, out := map[*ir.Instruction]upperHalves{}, map[*ir.Instruction]upperHalves{}
	for _, i := range is {
		in[i], out[i] = allUpperHalves, allUpperHalves
	}
	for changes := true; changes; {
		changes = false
		for n, i := range is {
			v := allUpperHalves
			if n == 0 {
				v = 0
			}
			for _, p := range i.Pred {
				v &= out[p]
			}
			o := v
			if !removed[i] {
				o = zeroUpperHalvesAfter(i, a, v)
			}
			changes = changes || v != in[i] || o != out[i]
			in[i], out[i] = v, o
		}
	}
	return in
}

// zeroUpperHalvesAfter returns the upper halves that are zero after i, given
// those that are before.
func zeroUpperHalvesAfter(i *ir.Instruction, a reg.Allocation, zero upperHalves) upperHalves {
	if i.Opcode == "CALL" || i.Native != nil {
		return 0
	}
	for _, r := range i.OutputRegisters() {
		if r.Mask()&^reg.S32.Mask() != 0 {
			zero &^= upperHalf(a.LookupRegisterDefault(r))
		}
	}
	double := len(i.Operands) == 3 && (i.Opcode == "SHLL" || i.Opcode == "SHRL") // x86's SHLD and SHRD
	if len(i.Operands) > 0 && zeroExtends(i.Opcode) && !double {
		if r, ok := i.Operands[len(i.Operands)-1].(reg.Register); ok {
			zero |= upperHalf(a.LookupRegisterDefault(r))
		}
	}
	return zero
}

// zeroExtends reports whether an instruction clears the upper half of its last
// operand, if that is a general-purpose register. Not all that do are listed. BSFL
// and BSRL are not, as they may keep it if their source is zero.
func zeroExtends(opcode string) bool {
	switch opcode {
	case "MOVL", "LEAL", "MOVBLZX", "MOVBLSX", "MOVWLZX", "MOVWLSX", "MOVBQZX", "MOVWQZX",
		"ADDL", "ADCL", "SUBL", "SBBL", "INCL", "DECL", "NEGL", "IMUL3L",
		"ANDL", "ORL", "XORL", "NOTL", "ANDNL",
		"SHLL", "SHRL", "SARL", "ROLL", "RORL", "SHLXL", "SHRXL", "SARXL", "RORXL",
		"BZHIL", "BEXTRL", "BLSRL", "BLSIL", "BLSMSKL",
		"POPCNTL", "LZCNTL", "TZCNTL", "BSWAPL":
		return true
	}
	return strings.HasPrefix(opcode, "CMOVL")
}
