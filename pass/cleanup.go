package pass

import (
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/reg"
)

// PruneJumpToFollowingLabel removes jump instructions that target the label
// that follows them, allowing only alignment padding (PCALIGN) and comments in
// between. Neither emits code that changes state, so falling through the
// padding reaches the label exactly as the jump would.
func PruneJumpToFollowingLabel(fn *ir.Function) error {
	// Removal of instructions has the potential to invalidate CFG structures.
	// Clear them to prevent accidental use of stale structures after this pass.
	invalidatecfg(fn)

	for i := 0; i+1 < len(fn.Nodes); i++ {
		node := fn.Nodes[i]

		// This node is an unconditional jump.
		inst, ok := node.(*ir.Instruction)
		if !ok || !inst.IsBranch || inst.IsConditional {
			continue
		}

		target := inst.TargetLabel()
		if target == nil {
			continue
		}

		// And the jump target is the next label, with only padding between.
		next := i + 1
		for next < len(fn.Nodes) && isPadding(fn.Nodes[next]) {
			next++
		}
		if next == len(fn.Nodes) {
			continue
		}
		lbl, ok := fn.Nodes[next].(ir.Label)
		if !ok || lbl != *target {
			continue
		}

		// Then the jump is unnecessary and can be removed.
		fn.Nodes = deletenode(fn.Nodes, i)
		i--
	}

	return nil
}

// isPadding reports whether n emits no code that changes state: a comment, or
// a PCALIGN pseudo-instruction, whose padding is no-ops.
func isPadding(n ir.Node) bool {
	switch n := n.(type) {
	case *ir.Comment:
		return true
	case *ir.Instruction:
		return n.Opcode == "PCALIGN"
	}
	return false
}

// PruneDanglingLabels removes labels that are not referenced by any branches.
func PruneDanglingLabels(fn *ir.Function) error {
	// Removal of labels has the potential to invalidate CFG structures.
	invalidatecfg(fn)

	// Count label references.
	count := map[ir.Label]int{}
	for _, n := range fn.Nodes {
		i, ok := n.(*ir.Instruction)
		if !ok || !i.IsBranch {
			continue
		}

		target := i.TargetLabel()
		if target == nil {
			continue
		}

		count[*target]++
	}

	// Look for labels with no references.
	for i := 0; i < len(fn.Nodes); i++ {
		node := fn.Nodes[i]
		lbl, ok := node.(ir.Label)
		if !ok {
			continue
		}

		if count[lbl] == 0 {
			fn.Nodes = deletenode(fn.Nodes, i)
			i--
		}
	}

	return nil
}

// PruneSelfMoves removes move instructions from one register to itself. Moves
// that clear the rest of the register are not among them: MOVL, and MOVQ between
// vector registers.
func PruneSelfMoves(fn *ir.Function) error {
	return removeinstructions(fn, func(i *ir.Instruction) bool {
		switch i.Opcode {
		case "MOVB", "MOVW", "MOVQ":
		default:
			return false
		}

		r, ok := i.Operands[0].(reg.Register)
		return ok && r.Kind() == reg.KindGP && i.Operands[0] == i.Operands[1]
	})
}

// removeinstructions deletes instructions from the given function which match predicate.
func removeinstructions(fn *ir.Function, predicate func(*ir.Instruction) bool) error {
	// Removal of instructions has the potential to invalidate CFG structures.
	// Clear them to prevent accidental use of stale structures after this pass.
	invalidatecfg(fn)

	for i := 0; i < len(fn.Nodes); i++ {
		n := fn.Nodes[i]

		inst, ok := n.(*ir.Instruction)
		if !ok || !predicate(inst) {
			continue
		}

		fn.Nodes = deletenode(fn.Nodes, i)
		i--
	}

	return nil
}

// deletenode deletes node i from nodes and returns the resulting slice.
func deletenode(nodes []ir.Node, i int) []ir.Node {
	n := len(nodes)
	copy(nodes[i:], nodes[i+1:])
	nodes[n-1] = nil
	return nodes[:n-1]
}

// invalidatecfg clears CFG structures.
func invalidatecfg(fn *ir.Function) {
	fn.LabelTarget = nil
	for _, i := range fn.Instructions() {
		i.Pred = nil
		i.Succ = nil
	}
}

// keepArguments preserves physical register arguments across self-move
// pruning for the arm64 printer, which can redirect a call to a twin.
// For example, MOVQ AX, v disappears if v gets AX. The new first instruction
// may only have v live on entry. Keep AX live too, but only if it was live
// before pruning: a virtual register may be live across a loop instead.
func keepArguments(prune FunctionPass) FunctionPass {
	return func(fn *ir.Function) error {
		entry := firstInstruction(fn)
		if err := prune(fn); err != nil {
			return err
		}
		first := firstInstruction(fn)
		if first == nil || first == entry {
			return nil
		}
		for id, mask := range first.LiveIn {
			if id.IsVirtual() {
				r := fn.Allocation.LookupDefault(id)
				first.LiveIn.Add(r, mask&entry.LiveIn[r])
			}
		}
		return nil
	}
}

func firstInstruction(fn *ir.Function) *ir.Instruction {
	for _, n := range fn.Nodes {
		if i, ok := n.(*ir.Instruction); ok {
			return i
		}
	}
	return nil
}
