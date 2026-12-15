package pass

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/honeycombio/avo/gotypes"
	"github.com/honeycombio/avo/internal/call"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// ZeroExtend32BitOutputs applies the rule that "32-bit operands generate a
// 32-bit result, zero-extended to a 64-bit result in the destination
// general-purpose register" (Intel Software Developer’s Manual, Volume 1,
// 3.4.1.1).
func ZeroExtend32BitOutputs(i *ir.Instruction) error {
	for j, op := range i.Outputs {
		if !operand.IsR32(op) {
			continue
		}
		r, ok := op.(reg.GP)
		if !ok {
			panic("r32 operand should satisfy reg.GP")
		}
		i.Outputs[j] = r.As64()
	}
	return nil
}

// ZeroExtendVectorOutputs applies the rule that instructions with a VEX or EVEX
// prefix clear the rest of a vector register that they write, beyond the 128 or
// 256 bits of their operand. Otherwise the register could be shared with another
// whose upper bits are still needed. Legacy SSE instructions keep the rest.
func ZeroExtendVectorOutputs(i *ir.Instruction) error {
	if !strings.HasPrefix(i.Opcode, "V") { // only those with such a prefix write vector registers
		return nil
	}
	for j, op := range i.Outputs {
		if r, ok := op.(reg.Vec); ok {
			i.Outputs[j] = r.AsZ()
		}
	}
	return nil
}

// WidenInputs corrects the inputs of instructions whose result may depend on the
// upper half of a 32-bit general-purpose register operand. Without it, a move that
// clears that half looks unnecessary (see PruneZeroExtendingSelfMoves).
//
// Go's assembler moves 64 bits from a general-purpose to a vector register, unless
// the instruction is MOVL. The others may leave their destination as it was, rather
// than clear its upper half: if the source is zero, or if the comparison fails. And
// the text of a native instruction names all of the register.
func WidenInputs(i *ir.Instruction) error {
	switch i.Opcode {
	case "MOVD", "MOVQ", "MOVDQ2Q", "BSFL", "BSRL", "CMPXCHGL", ir.NativeOpcode:
	default:
		return nil
	}
	for j, op := range i.Inputs {
		if r, ok := op.(reg.GP); ok && operand.IsR32(op) {
			i.Inputs[j] = r.As64()
		}
	}
	return nil
}

// definedness computes the registers that may have been written before each
// instruction.
func definedness(fn *ir.Function) error {
	is := fn.Instructions()

	// Initialize. Code that cannot be reached would look as if nothing had been
	// written to the registers it reads, and other registers would replace them.
	// That would do no harm, but look wrong, so take all to be written there.
	reachable := reachableInstructions(is)
	all := reg.NewEmptyMaskSet()
	for _, i := range is {
		all.Update(reg.NewMaskSetFromRegisters(i.Registers()))
	}
	for _, i := range is {
		i.Defined = reg.NewEmptyMaskSet()
		if !reachable[i] {
			i.Defined = all.Clone()
		}
	}

	// Iterative dataflow analysis.
	for {
		changes := false

		for _, i := range is {
			if !reachable[i] {
				continue
			}
			for _, p := range i.Pred {
				if p == nil || !reachable[p] {
					continue
				}
				changes = i.Defined.Update(p.Defined) || changes
			}
			outs := reg.NewMaskSetFromRegisters(i.OutputRegisters())
			for _, s := range i.Succ {
				if s == nil {
					continue
				}
				// We avoid tracking in and out separately by directly updating
				// our successors. The set of defined registers only ever grows,
				// we don't have to concern ourselves with kills.
				changes = s.Defined.Update(outs) || changes
			}
		}

		if !changes {
			break
		}
	}
	return nil
}

// reachableInstructions returns the instructions that control flow can reach from
// the first one.
func reachableInstructions(is []*ir.Instruction) map[*ir.Instruction]bool {
	reachable := map[*ir.Instruction]bool{}
	var visit []*ir.Instruction
	if len(is) > 0 {
		visit = append(visit, is[0])
	}
	for len(visit) > 0 {
		i := visit[len(visit)-1]
		visit = visit[:len(visit)-1]
		if i != nil && !reachable[i] {
			reachable[i] = true
			visit = append(visit, i.Succ...)
		}
	}
	return reachable
}

// Liveness computes register liveness.
func Liveness(fn *ir.Function) error {
	// Note this implementation is initially naive so as to be "obviously correct".
	// There are a well-known optimizations we can apply if necessary.

	if err := definedness(fn); err != nil {
		return err
	}

	is := fn.Instructions()

	// Process instructions in reverse: poor approximation to topological sort.
	// TODO(mbm): process instructions in topological sort order
	for l, r := 0, len(is)-1; l < r; l, r = l+1, r-1 {
		is[l], is[r] = is[r], is[l]
	}

	// Initialize.
	for _, i := range is {
		i.LiveIn = reg.NewMaskSetFromRegisters(i.InputRegisters())
		for id, mask := range i.LiveIn {
			if id.IsVirtual() && !i.Defined.Has(id) {
				// Virtual registers that haven't been written to yet aren't
				// actually live.
				i.LiveIn.Discard(id, mask)
			}
		}
		i.LiveOut = reg.NewEmptyMaskSet()
	}

	// Iterative dataflow analysis.
	for {
		changes := false

		for _, i := range is {
			// out[n] = UNION[s IN succ[n]] in[s]
			for _, s := range i.Succ {
				if s == nil {
					continue
				}
				changes = i.LiveOut.Update(s.LiveIn) || changes
			}

			// in[n] = use[n] UNION (out[n] - def[n])
			def := reg.NewMaskSetFromRegisters(i.OutputRegisters())
			changes = i.LiveIn.Update(i.LiveOut.Difference(def)) || changes
		}

		if !changes {
			break
		}
	}

	passRegisters(fn)

	return nil
}

// allocators returns an allocator for each kind of register in fn. If fn calls
// other functions, they do not allocate the base pointer, which the callee may
// need to be the frame pointer (see VerifyBasePointer).
func allocators(fn *ir.Function) (map[reg.Kind]*Allocator, error) {
	calls := slices.ContainsFunc(fn.Instructions(), isCall)
	all := has32VectorRegisters(fn)
	as := map[reg.Kind]*Allocator{}
	for _, i := range fn.Instructions() {
		for _, r := range i.Registers() {
			k := r.Kind()
			if as[k] != nil {
				continue
			}
			f := reg.FamilyOfKind(k)
			if f == nil {
				return nil, errors.New("unknown register family")
			}
			a, err := NewAllocator(slices.DeleteFunc(f.Registers(), func(r reg.Physical) bool {
				return calls && (r.Info()&reg.BasePointer) != 0 || !all && needsAVX512(r)
			}))
			if err != nil {
				return nil, err
			}
			as[k] = a
		}
	}
	return as, nil
}

// AllocateRegisters performs register allocation.
func AllocateRegisters(fn *ir.Function) error {
	// Initialize one allocator per kind.
	as, err := allocators(fn)
	if err != nil {
		return err
	}

	// De-prioritize the base pointer register. This can be used as a general
	// purpose register, but it's callee-save so needs to be saved/restored if
	// it is clobbered. For this reason we prefer to avoid using it unless
	// forced to by register pressure.
	for k, a := range as {
		f := reg.FamilyOfKind(k)
		for _, r := range f.Registers() {
			if (r.Info() & reg.BasePointer) != 0 {
				// Negative priority penalizes this register relative to all
				// others (having default zero priority).
				a.SetPriority(r.ID(), -1)
			}
		}
	}

	// Populate registers to be allocated.
	for _, i := range fn.Instructions() {
		for _, r := range i.Registers() {
			as[r.Kind()].Add(r.ID())
		}
	}

	// Record register interferences.
	passed := passedAfter(fn)
	for _, i := range fn.Instructions() {
		separateOutputs(i, passed[i], as)
		separateUndefined(i, as)
		separateHighBytes(i, as)
		if i.Native != nil {
			separateOperands(i, as)
		}
	}

	// Execute register allocation.
	fn.Allocation = reg.NewEmptyAllocation()
	for k, a := range as {
		al, err := a.Allocate()
		if err != nil {
			if reasons := unavailable(fn, k, passed); len(reasons) > 0 {
				return fmt.Errorf("function %s: %w (%s)", fn.Name, err, strings.Join(reasons, "; "))
			}
			return err
		}
		if err := fn.Allocation.Merge(al); err != nil {
			return err
		}
	}

	return nil
}

// unavailable returns the reasons why fn may have fewer registers of a kind than the
// author expects.
func unavailable(fn *ir.Function, k reg.Kind, passed map[*ir.Instruction]reg.MaskSet) []string {
	var reasons []string
	all := reg.NewEmptyMaskSet()
	for _, s := range passed {
		all.Update(s.OfKind(k))
	}
	if rs := call.Allocatable(all); len(rs) > 0 {
		reason := "in parts of the function, virtual registers cannot use " + strings.Join(rs, ", ") + ", as another function may read what was written there"
		if !fn.NoRegisterArguments && slices.ContainsFunc(fn.Instructions(), call.CallsOrJumps) {
			reason += "; if those it calls have no arguments in registers, use NoRegisterArguments"
		}
		reasons = append(reasons, reason)
	}
	if k == reg.KindGP && slices.ContainsFunc(fn.Instructions(), isCall) {
		reasons = append(reasons, "BP is not available, as the function uses CALL")
	}
	if k == reg.KindVector && !has32VectorRegisters(fn) {
		reasons = append(reasons, "vector registers 16 to 31 are not available, as the function uses no AVX-512 instructions")
	}
	return reasons
}

// separateOutputs records that the registers that i writes interfere with the
// others that are live after it, or passed to another function.
func separateOutputs(i *ir.Instruction, passed reg.MaskSet, as map[reg.Kind]*Allocator) {
	for _, d := range i.OutputRegisters() {
		if v, ok := d.(reg.Vec); ok && i.Native != nil {
			d = v.AsZ() // the text may clear the rest, or not
		}
		k := d.Kind()
		out := i.LiveOut.OfKind(k)
		out.Update(passed.OfKind(k))
		out.DiscardRegister(d)
		as[k].AddInterferenceSet(d, out)
	}
}

// separateUndefined records that a virtual register that i reads, but nothing has
// written, interferes with the other registers it reads. Its value does not
// matter, so it is not live before i, but some instructions still need it to be
// another register. An example is a gather, which merges with its destination and
// faults if that is also its index or mask.
func separateUndefined(i *ir.Instruction, as map[reg.Kind]*Allocator) {
	rs := i.InputRegisters()
	for _, r := range rs {
		if !r.ID().IsVirtual() || i.Defined.Has(r.ID()) {
			continue
		}
		others := reg.NewMaskSetFromRegisters(rs).OfKind(r.Kind())
		others.DiscardRegister(r)
		as[r.Kind()].AddInterferenceSet(r, others)
	}
}

// separateOperands keeps registers of a native instruction apart that liveness
// alone would let share. Its text may be several instructions, so an operand
// written by one may overlap with another that a later one reads. And a single
// instruction may not allow it: not for two results, nor for the status of a
// store-exclusive and its address or data, nor for the result of a gather and its
// index.
func separateOperands(i *ir.Instruction, as map[reg.Kind]*Allocator) {
	rs := i.Registers()
	for x, r := range rs {
		for _, s := range rs[x+1:] {
			if r.Kind() == s.Kind() && r.ID() != s.ID() {
				as[r.Kind()].AddInterference(r.ID(), s.ID())
			}
		}
	}
}

// BindRegisters applies the result of register allocation, replacing all virtual registers with their assigned physical registers.
func BindRegisters(fn *ir.Function) error {
	for _, i := range fn.Instructions() {
		for idx := range i.Operands {
			i.Operands[idx] = operand.ApplyAllocation(i.Operands[idx], fn.Allocation)
		}
		for idx := range i.Inputs {
			i.Inputs[idx] = operand.ApplyAllocation(i.Inputs[idx], fn.Allocation)
		}
		for idx := range i.Outputs {
			i.Outputs[idx] = operand.ApplyAllocation(i.Outputs[idx], fn.Allocation)
		}
	}
	return nil
}

// VerifyAllocation performs sanity checks following register allocation.
func VerifyAllocation(fn *ir.Function) error {
	// All registers should be physical.
	for _, i := range fn.Instructions() {
		for _, r := range i.Registers() {
			if reg.ToPhysical(r) == nil {
				return errors.New("non physical register found")
			}
		}
	}

	return nil
}

// EnsureBasePointerCalleeSaved ensures that the base pointer register will be
// saved and restored if it has been clobbered by the function.
func EnsureBasePointerCalleeSaved(fn *ir.Function) error {
	// Check to see if the base pointer is written to.
	if !slices.ContainsFunc(fn.Instructions(), writesBasePointer) {
		return nil
	}

	// This function clobbers the base pointer register so we need to ensure it
	// will be saved and restored. The Go assembler will do this automatically,
	// with a few exceptions detailed below. In summary, we can usually ensure
	// this happens by ensuring the function is not frameless (apart from
	// NOFRAME functions).
	//
	// Reference: https://github.com/golang/go/blob/3f4977bd5800beca059defb5de4dc64cd758cbb9/src/cmd/internal/obj/x86/obj6.go#L591-L609
	//
	//		var bpsize int
	//		if ctxt.Arch.Family == sys.AMD64 &&
	//			!p.From.Sym.NoFrame() && // (1) below
	//			!(autoffset == 0 && p.From.Sym.NoSplit()) && // (2) below
	//			!(autoffset == 0 && !hasCall) { // (3) below
	//			// Make room to save a base pointer.
	//			// There are 2 cases we must avoid:
	//			// 1) If noframe is set (which we do for functions which tail call).
	//			// 2) Scary runtime internals which would be all messed up by frame pointers.
	//			//    We detect these using a heuristic: frameless nosplit functions.
	//			//    TODO: Maybe someday we label them all with NOFRAME and get rid of this heuristic.
	//			// For performance, we also want to avoid:
	//			// 3) Frameless leaf functions
	//			bpsize = ctxt.Arch.PtrSize
	//			autoffset += int32(bpsize)
	//			p.To.Offset += int64(bpsize)
	//		} else {
	//			bpsize = 0
	//		}
	//
	if fn.Attributes.NOFRAME() {
		return errors.New("NOFRAME function clobbers base pointer register")
	}

	if fn.LocalSize == 0 {
		fn.AllocLocal(int(gotypes.PointerSize))
		// Nothing uses these locals, which the author does not know about.
		for _, i := range fn.Instructions() {
			fn.NoLocalPointers = fn.NoLocalPointers || i.Opcode == "CALL"
		}
	}

	return nil
}
