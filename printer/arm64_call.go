package printer

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/honeycombio/avo/internal/call"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/reg"
)

// A CALL lowers to the arm64 instruction of the same name, for callees that use
// ABI0: assembly functions, and Go functions through their wrappers. x86 passes
// the arguments from 0(SP) and arm64 from 8(RSP), above the saved link register,
// which is the shift frameAdjust already applies to every local. So the same
// stores set up the arguments on both.
//
// A caller with locals needs NO_LOCAL_POINTERS on either architecture. See
// build.NoLocalPointers.
//
// ABI0 preserves no register but g. pass.VerifyCalls refuses to keep a value in a
// virtual register across a call, and checkCalls in a physical one too. The amd64
// printer leaves those to the author, whose own functions may keep to a private
// convention; calls that return a result in a register do not lower, as it looks
// like a register that was live across the call.
//
// Nor does avo know of arguments in registers, which such a convention may have.
// So everything here that removes or renames a register takes a call to read them
// all (readsFamily, familyEffects): each holds at the call what the x86 program
// left in it, under the name armReg gives it.

// A tail call, RET to a function, is the same on both architectures: it restores
// the link register if it was saved, releases the frame and jumps. The arguments
// are those of the caller, where the function already has them. It reads all
// registers as well, for the same reason.

// The same goes for the return of an internal function, which may have results in
// registers. A call that avo prints cannot use them, but one written as a native
// instruction can, as can a function that gets them as arguments.

// readByOthers reports whether ins passes control to another function that may
// read any register.
func readByOthers(ins *ir.Instruction) bool {
	return ins.Opcode == "CALL" || ins.IsTailCall() || len(ins.Passed) > 0
}

// checkCalls reports whether the calls in f, if any, can be lowered.
func (p *arm64) checkCalls(f *ir.Function) error {
	for _, i := range f.Instructions() {
		if i.Opcode != "CALL" && !i.IsTailCall() {
			continue
		}
		err := checkTarget(i.SymbolTarget())
		if err == nil && i.Opcode == "CALL" {
			err = checkCall(f, i)
		}
		if err == nil {
			err = p.checkTwin(f, i)
		}
		if err != nil {
			return fmt.Errorf("arm64: %s: %s %s: %w", f.Name, i.Opcode, i.Operands[0].Asm(), err)
		}
	}
	return nil
}

// checkTwin checks a redirected call against the function that will
// actually run. The passes checked the named one.
func (p *arm64) checkTwin(f *ir.Function, i *ir.Instruction) error {
	name, _, e := p.resolveTarget(i.SymbolTarget())
	if e.fn == nil || e.fn.Name == name {
		return nil
	}
	if f.NoRegisterArguments && len(e.arguments) > 0 {
		return fmt.Errorf("NoRegisterArguments: twin %s reads %s on entry", e.fn.Name, strings.Join(e.arguments, ", "))
	}
	if i.Opcode == "CALL" && f.LocalSize != 0 && !f.NoLocalPointers && !e.leaf {
		return fmt.Errorf("twin %s is not a NOSPLIT leaf; use NoLocalPointers if the locals hold no pointers", e.fn.Name)
	}
	return nil
}

// checkTarget reports whether a call can be to target.
func checkTarget(target string) error {
	switch {
	case target == "":
		return errors.New("the target must be a function symbol, as in runtime·memmove(SB)")
	case !atEntry(target):
		return errors.New("the target must be the start of a function, as offsets into one differ between architectures")
	case strings.Contains(target, "<ABIInternal>"):
		return errors.New("ABIInternal passes arguments in registers, which differ between architectures")
	}
	checkSingleLine("call target", target)
	return nil
}

func checkCall(f *ir.Function, i *ir.Instruction) error {
	switch {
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
	_, rest, e := p.resolveTarget(target)
	if e.fn == nil {
		return target
	}
	return renamed(e.fn, p.names[e.fn.Name]).Symbol() + rest
}

// resolveTarget returns the name called, the suffix to preserve and the
// function emitted for it, if the symbol belongs to this file.
func (p *arm64) resolveTarget(target string) (string, string, emittedFunction) {
	name, rest, ok := call.SplitTarget(target)
	if e := p.defined[name]; ok && e.fn != nil && e.fn.IsInternal == !strings.HasPrefix(target, dot) {
		return name, rest, e
	}
	return "", "", emittedFunction{}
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
