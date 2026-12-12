package printer

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// A CALL lowers to the arm64 instruction of the same name, for callees that use
// ABI0: assembly functions, and Go functions through their wrappers. x86 passes
// the arguments from 0(SP) and arm64 from 8(RSP), above the saved link register,
// which is the shift frameAdjust already applies to every local. So the same
// stores set up the arguments on both.
//
// ABI0 preserves no register but g. avo does not model that: it would keep a
// value in a register across the call without complaint. checkCalls refuses
// instead. The amd64 printer leaves this to the author, whose own functions may
// keep to a private convention; calls that return a result in a register do not
// lower, as it looks like a register that was live across the call. Nor do calls
// that pass an argument in one: nothing here would keep its value there until
// the call, and coalescing may remove what looks like a load of no use. That is
// certain for a callee in the same file, whose registers live on entry are
// known. For others, a register loaded before the call and never read gives it
// away, but one that is computed, as by ADDQ, goes unnoticed.

// checkCalls reports whether the calls in f, if any, can be lowered.
func (p *arm64) checkCalls(f *ir.Function) error {
	if !hasCall(f.Nodes) {
		return nil
	}
	unread := unreadLoads(f.Nodes)
	for _, i := range f.Instructions() {
		if i.Opcode != "CALL" {
			continue
		}
		target := i.Operands[0].Asm()
		err := checkCall(f, i)
		if err == nil {
			err = p.checkCallee(target)
		}
		if r, ok := unread[i]; ok && err == nil {
			err = fmt.Errorf("%s is loaded before the call but never read: pass arguments in the frame (AllocLocal), or remove the load", r)
		}
		if err != nil {
			return fmt.Errorf("arm64: %s: CALL %s: %w", f.Name, target, err)
		}
	}
	return nil
}

// checkCallee checks that the function called by target takes no arguments in
// registers, if it is in this file. Only physical registers can be arguments: a
// virtual one live on entry is just undefined, as when an instruction replaces
// part of it.
func (p *arm64) checkCallee(target string) error {
	name, _, ok := splitTarget(target)
	if !ok || p.defined[name] == nil {
		return nil
	}
	callee := p.defined[name]
	args := reg.NewEmptyMaskSet()
	// Not LiveIn of the first instruction: a copy of an argument to a virtual
	// register is pruned if both are allocated the same register.
	for id, mask := range callee.EntryLive {
		if id.IsPhysical() {
			args.Add(id, mask)
		}
	}
	if live := liveRegisters(args, callee.Allocation); len(live) > 0 {
		return fmt.Errorf("it reads %s from its caller: pass arguments in the frame (AllocLocal)", strings.Join(live, ", "))
	}
	return nil
}

// unreadLoads returns, for each call, a register that was loaded before it and
// that nothing can read, if there is one. Only moves, LEA and zeroing count:
// other instructions may have results that are not wanted.
func unreadLoads(nodes []ir.Node) map[*ir.Instruction]string {
	g, ok := buildCFG(nodes)
	if !ok {
		return nil // only JMP out of the function, which does not lower
	}
	found := map[*ir.Instruction]string{}
	for k, i := range g.ins {
		r, ok := loadedRegister(i)
		if !ok {
			continue
		}
		for _, c := range unreadAtCalls(g, k, r) {
			if _, dup := found[c]; !dup {
				found[c] = r.Asm()
			}
		}
	}
	return found
}

// loadedRegister returns the register i loads, if that is all i does.
func loadedRegister(i *ir.Instruction) (reg.Register, bool) {
	n := len(i.Operands)
	if n < 2 {
		return nil, false
	}
	zero := strings.HasPrefix(i.Opcode, "XOR") && i.Operands[0] == i.Operands[n-1]
	if !zero && !strings.HasPrefix(i.Opcode, "MOV") && !strings.HasPrefix(i.Opcode, "LEA") {
		return nil, false
	}
	r, ok := i.Operands[n-1].(reg.Register)
	return r, ok
}

// unreadAtCalls returns the calls that the value instruction k gives r can
// reach, or none if something reads it.
func unreadAtCalls(g cfg, k int, r reg.Register) []*ir.Instruction {
	names := func(rs []reg.Register) bool {
		return slices.ContainsFunc(rs, func(s reg.Register) bool { return s.ID() == r.ID() })
	}
	var calls []*ir.Instruction
	seen := make([]bool, len(g.ins))
	work := slices.Clone(g.succ[k])
	for len(work) > 0 {
		j := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[j] {
			continue
		}
		seen[j] = true
		i := g.ins[j]
		switch {
		case names(i.InputRegisters()):
			return nil
		case i.Opcode == "CALL":
			calls = append(calls, i)
		case names(i.OutputRegisters()):
		default:
			work = append(work, g.succ[j]...)
		}
	}
	return calls
}

func checkCall(f *ir.Function, i *ir.Instruction) error {
	target, ok := i.Operands[0].(operand.LabelRef)
	switch {
	case !ok || !strings.HasSuffix(string(target), "(SB)"):
		return errors.New("the target must be a function symbol, as in runtime·memmove(SB)")
	case !atEntry(string(target)):
		return errors.New("the target must be the start of a function, as offsets into one differ between architectures")
	case strings.Contains(string(target), "<ABIInternal>"):
		return errors.New("ABIInternal passes arguments in registers, which differ between architectures")
	case f.Attributes.NOFRAME():
		return errors.New("a NOFRAME function does not save the link register, so it could not return")
	case i.LiveOut == nil:
		return errors.New("no liveness information (run pass.Compile first)")
	}
	if live := liveRegisters(i.LiveOut, f.Allocation); len(live) > 0 {
		return fmt.Errorf("%s would be overwritten: store what is needed after the call in the frame (AllocLocal)",
			strings.Join(live, ", "))
	}
	return nil
}

// atEntry reports whether a target ending in "(SB)" has no offset but zero. A
// sign is always an offset: a symbol cannot contain one.
func atEntry(target string) bool {
	name := strings.TrimSuffix(target, "(SB)")
	sign := strings.IndexAny(name, "+-")
	return sign < 0 || name[sign:] == "+0"
}

// liveRegisters returns the x86 names of the registers in s, other than the
// stack pointer and the pseudo registers.
func liveRegisters(s reg.MaskSet, a reg.Allocation) []string {
	var names []string
	for id := range s {
		spec := reg.S64
		switch id.Kind() {
		case reg.KindGP:
		case reg.KindVector:
			spec = reg.S128
		case reg.KindOpmask:
		case reg.KindPseudo:
			continue
		}
		r := reg.LookupID(a.LookupDefault(id), spec)
		if r == nil {
			names = append(names, "an unallocated register")
			continue
		}
		if r.Asm() != "SP" {
			names = append(names, r.Asm())
		}
	}
	sort.Strings(names)
	return names
}

// callTarget returns the symbol to call for target. Functions of the file being
// printed are called by the names they were given on arm64, and those skipped in
// favor of a twin by the twin's.
func (p *arm64) callTarget(target string) string {
	name, rest, ok := splitTarget(target)
	if fn := p.defined[name]; ok && fn != nil {
		return dot + arm64Name(fn.Name) + rest
	}
	return target
}

// splitTarget splits a symbol of this package into its name and what follows:
// "(SB)", perhaps after an ABI or a zero offset. A file-local symbol is not
// one, as avo's functions never are.
func splitTarget(target string) (name, rest string, ok bool) {
	s, ok := strings.CutPrefix(target, dot)
	if !ok {
		return "", "", false
	}
	end := strings.IndexAny(s, "<+(")
	if end < 0 {
		return "", "", false
	}
	switch rest = s[end:]; rest {
	case "(SB)", "+0(SB)", "<ABI0>(SB)":
		return s[:end], rest, true
	}
	return "", "", false
}

// Promoted stack slots and calls.
//
// A promoted slot keeps its place in the frame, its home, which the callee may
// read or write: it cannot be told from here which slots are its arguments and
// results. So at each call a slot's home is brought up to date if the register
// may be newer (save), and the register is loaded again if the slot is read
// later (reload). Argument slots need no special treatment. Neither do slots
// that only hold registers over the call: promoting those would add moves and
// remove none, so stackSlotPromotions leaves them in memory (see callCost).

// callSpill is what a call does with promoted slots, by displacement.
type callSpill struct{ save, reload []int }

// callPlan maps the node index of each CALL to its callSpill.
type callPlan map[int]callSpill

func hasCall(nodes []ir.Node) bool {
	for _, n := range nodes {
		if i, ok := n.(*ir.Instruction); ok && i.Opcode == "CALL" {
			return true
		}
	}
	return false
}

// planCalls returns what each call must save and reload if slots are promoted,
// for a function whose control flow g describes.
func planCalls(g cfg, slots []int) callPlan {
	plan := callPlan{}
	for k, i := range g.ins {
		if i.Opcode == "CALL" {
			plan[g.node[k]] = callSpill{}
		}
	}
	if len(plan) == 0 {
		return plan
	}
	for _, d := range slots {
		newer := slotWritten(g, d)
		live := liveOut(g, func(k int) (use, kill bool) {
			if g.ins[k].Opcode == "CALL" {
				return newer[k], true
			}
			s, ok := slotEffect(g.ins[k])
			return ok && s.disp == d && s.use, ok && s.disp == d && s.def
		})
		for k, i := range g.ins {
			if i.Opcode != "CALL" {
				continue
			}
			c := plan[g.node[k]]
			if newer[k] {
				c.save = append(c.save, d)
			}
			if live[k] {
				c.reload = append(c.reload, d)
			}
			plan[g.node[k]] = c
		}
	}
	return plan
}

// slotWritten returns, for each instruction, whether slot d may have been
// written since the last call, or since entry.
func slotWritten(g cfg, d int) []bool {
	in := make([]bool, len(g.ins))
	for changed := true; changed; {
		changed = false
		for k, i := range g.ins {
			s, ok := slotEffect(i)
			out := in[k] && i.Opcode != "CALL" || ok && s.disp == d && s.def
			for _, n := range g.succ[k] {
				if out && !in[n] {
					in[n], changed = true, true
				}
			}
		}
	}
	return in
}

// callCost returns the weight of the saves and reloads that promoting slot d
// would add, on the scale of frameAccess.weight.
func callCost(g cfg, d int, depth []int) int {
	cost := 0
	for idx, c := range planCalls(g, []int{d}) {
		cost += (len(c.save) + len(c.reload)) * refWeight(depth[idx])
	}
	return cost
}

// lowerCall emits a call with its saves and reloads.
func (p *arm64) lowerCall(target string, s callSpill) {
	checkSingleLine("call target", target)
	for _, d := range s.save {
		p.emitf("MOVD %s, %d(RSP)", p.slotReg[d], d+pseudoSPLocalOffset)
	}
	p.emitf("CALL %s", p.callTarget(target))
	for _, d := range s.reload {
		p.emitf("MOVD %d(RSP), %s", d+pseudoSPLocalOffset, p.slotReg[d])
	}
}

// callsFor returns the call plan for a promotion.
func callsFor(nodes []ir.Node, slotReg map[int]string) callPlan {
	if len(slotReg) == 0 || !hasCall(nodes) {
		return nil
	}
	g, ok := buildCFG(nodes)
	if !ok {
		return nil // stackSlotPromotions allows no such function; validation fails
	}
	slots := make([]int, 0, len(slotReg))
	for d := range slotReg {
		slots = append(slots, d)
	}
	sort.Ints(slots)
	return planCalls(g, slots)
}
