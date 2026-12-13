package pass_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/reg"
)

// TestAllocateRegistersRandom allocates registers for random programs, which read
// some virtual registers before anything is written to them. It then follows
// random paths through each program, and checks that registers still hold what was
// written to them when they are read.
func TestAllocateRegistersRandom(t *testing.T) {
	for seed := range int64(2000) {
		r := rand.New(rand.NewSource(seed))
		fn := BuildFunction(t, randomProgram(r),
			pass.PruneJumpToFollowingLabel, pass.PruneDanglingLabels, pass.LabelTarget, pass.CFG)
		for _, i := range fn.Instructions() {
			if err := pass.ZeroExtend32BitOutputs(i); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []pass.FunctionPass{pass.Liveness, pass.AllocateRegisters} {
			if err := p(fn); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
		for range 10 {
			if err := checkPath(r, fn); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
	}
}

// randomProgram builds a function with 8 virtual registers, loops and branches.
func randomProgram(r *rand.Rand) *build.Context {
	const labels = 4
	ctx := build.NewContext()
	ctx.Function("random")
	v := make([]reg.GPVirtual, 8)
	for i := range v {
		v[i] = ctx.GP64()
	}
	mem := func() operand.Mem { return operand.Mem{Base: v[r.Intn(8)], Index: v[r.Intn(8)], Scale: 1} }
	for l := range labels {
		for range r.Intn(8) {
			a, b := v[r.Intn(8)], v[r.Intn(8)]
			switch r.Intn(10) {
			case 0, 1:
				ctx.MOVQ(a, b)
			case 2:
				ctx.MOVL(a.As32(), b.As32())
			case 3:
				ctx.MOVB(a.As8L(), b.As8L())
			case 4:
				ctx.MOVW(a.As16(), b.As16())
			case 5:
				ctx.ADDQ(a, b)
			case 6:
				ctx.XORQ(a, b)
			case 7:
				ctx.LEAQ(mem(), b)
			case 8:
				ctx.MOVQ(b, mem())
			case 9:
				ctx.XCHGQ(a, b)
			}
		}
		target := operand.LabelRef(fmt.Sprintf("l%d", r.Intn(labels)))
		switch r.Intn(4) {
		case 0:
			ctx.JMP(target)
		case 1, 2:
			ctx.JNE(target)
		}
		ctx.Label(fmt.Sprintf("l%d", l))
	}
	ctx.RET()
	return ctx
}

// checkPath follows a random path through a function whose registers have been
// allocated.
func checkPath(r *rand.Rand, fn *ir.Function) error {
	// A part of a register is one bit of its mask.
	type part struct {
		id  reg.ID
		bit int
	}
	holds := map[part]reg.ID{} // the virtual register each part of a physical one was last written as
	written := map[part]bool{} // parts of virtual registers written on this path
	parts := func(r reg.Register, f func(virtual, physical part)) {
		for bit := range 4 {
			if r.Mask()&(1<<bit) != 0 {
				f(part{r.ID(), bit}, part{fn.Allocation.LookupDefault(r.ID()), bit})
			}
		}
	}

	i := fn.Instructions()[0]
	for range 50 {
		readBy := map[part]reg.ID{}
		for _, in := range i.InputRegisters() {
			var err error
			parts(in, func(v, p part) {
				if written[v] && holds[p] != v.id {
					err = fmt.Errorf("%s reads %v, which has been overwritten by %v", i.Opcode, v.id, holds[p])
				}
				if other, found := readBy[p]; found && other != v.id {
					err = fmt.Errorf("%s reads %v and %v from the same register", i.Opcode, v.id, other)
				}
				readBy[p] = v.id
			})
			if err != nil {
				return err
			}
		}
		for _, out := range i.OutputRegisters() {
			parts(out, func(v, p part) {
				holds[p] = v.id
				written[v] = true
			})
		}
		if len(i.Succ) == 0 {
			return nil
		}
		if i = i.Succ[r.Intn(len(i.Succ))]; i == nil {
			return nil
		}
	}
	return nil
}
