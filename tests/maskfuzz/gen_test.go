package maskfuzz

import (
	"fmt"
	"math/rand/v2"
	"reflect"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// The layout of the state that programs get, in bytes.
const (
	gpOffset   = 0
	maskOffset = 128
	vecOffset  = 256
	bufOffset  = 2048
)

// program is a function under construction. Some of its registers have not been
// written to.
type program struct {
	*build.Context

	rand  *rand.Rand
	state reg.GPVirtual // points to the state
	gps   []reg.GPVirtual
	vecs  []reg.VecVirtual // all 64 bytes
	masks []reg.OpmaskVirtual
}

// newProgram returns the program of a seed.
func newProgram(seed uint64) (*ir.File, error) {
	p := &program{Context: build.NewContext(), rand: rand.New(rand.NewPCG(seed, 0))}
	p.Function("program")
	p.SignatureExpr("func(st *byte)")
	p.state = p.GP64()
	p.MOVQ(operand.NewParamAddr("st", 0), p.state)
	for i := range 2 + p.rand.IntN(5) {
		p.gps = append(p.gps, p.GP64())
		if p.rand.IntN(3) > 0 {
			p.MOVQ(p.mem(gpOffset+8*i), p.gps[i])
		}
	}
	for i := range 3 + p.rand.IntN(10) {
		p.vecs = append(p.vecs, p.ZMM())
		if p.rand.IntN(3) > 0 {
			p.VMOVDQU64(p.mem(vecOffset+64*i), p.vecs[i])
		}
	}
	for i := range 2 + p.rand.IntN(2) {
		p.masks = append(p.masks, p.K())
		if p.rand.IntN(3) > 0 {
			p.KMOVQ(p.mem(maskOffset+8*i), p.masks[i])
		}
	}

	p.blocks(1 + p.rand.IntN(6))

	for i, r := range p.gps {
		p.MOVQ(r, p.mem(gpOffset+8*i))
	}
	for i, r := range p.vecs {
		p.VMOVDQU64(r, p.mem(vecOffset+64*i))
	}
	for i, r := range p.masks {
		p.KMOVQ(r, p.mem(maskOffset+8*i))
	}
	p.RET()
	return p.Result()
}

// blocks adds blocks that may jump back, a limited number of times, or forward.
func (p *program) blocks(n int) {
	label := func(i int) operand.LabelRef { return operand.LabelRef(fmt.Sprintf("block%d", i)) }
	left := p.GP64()
	p.MOVQ(operand.U32(6), left)
	for i := range n {
		p.Label(string(label(i)))
		for range 1 + p.rand.IntN(9) {
			p.replace()
			p.step()
		}
		switch p.rand.IntN(4) {
		case 0, 1:
			p.DECQ(left)
			p.JEQ(operand.LabelRef("end"))
			p.jump(label(p.rand.IntN(i + 1)))
		case 2:
			if i+1 < n {
				p.jump(label(i + 1 + p.rand.IntN(n-i-1)))
			}
		}
	}
	p.JMP(operand.LabelRef("end"))
	p.Label("end")
}

// jump adds a conditional jump.
func (p *program) jump(to operand.LabelRef) {
	if p.rand.IntN(2) == 0 {
		p.CMPQ(p.gp(), p.gp())
		p.JCS(to)
	} else {
		p.KORTESTQ(p.mask(), p.mask())
		p.JEQ(to)
	}
}

// mem returns memory at an offset into the state.
func (p *program) mem(offset int) operand.Mem { return operand.Mem{Base: p.state, Disp: offset} }

// buf returns a word of memory that programs read and write.
func (p *program) buf() operand.Mem { return p.mem(bufOffset + 8*p.rand.IntN(64)) }

func (p *program) gp() reg.GPVirtual       { return pick(p, p.gps) }
func (p *program) vec() reg.VecVirtual     { return pick(p, p.vecs) }
func (p *program) mask() reg.OpmaskVirtual { return pick(p, p.masks) }

// pick returns one of several.
func pick[T any](p *program, from []T) T { return from[p.rand.IntN(len(from))] }

// replace may replace a register by one that nothing has written to.
func (p *program) replace() {
	switch p.rand.IntN(16) {
	case 0, 1:
		p.gps[p.rand.IntN(len(p.gps))] = p.GP64()
	case 2, 3, 4, 5:
		p.vecs[p.rand.IntN(len(p.vecs))] = p.ZMM()
	case 6:
		p.masks[p.rand.IntN(len(p.masks))] = p.K()
	}
}

// emit adds one of several instructions.
func (p *program) emit(opcodes []string, ops ...operand.Op) {
	args := make([]reflect.Value, len(ops))
	for i := range ops {
		args[i] = reflect.ValueOf(&ops[i]).Elem()
	}
	reflect.ValueOf(p.Context).MethodByName(pick(p, opcodes)).Call(args)
}

// masked returns opcodes and their versions that clear what is not in the mask.
func masked(opcodes ...string) []string {
	var all []string
	for _, o := range opcodes {
		all = append(all, o, o, o+"_Z")
	}
	return all
}

// step adds an instruction, with others that it needs.
func (p *program) step() {
	switch k := p.rand.IntN(44); {
	case k < 13:
		p.gpStep()
	case k < 21:
		p.fixedStep()
	case k < 26:
		p.maskStep()
	case k < 40:
		p.vecStep()
	default:
		p.gatherStep()
	}
}

// gpStep adds an instruction on general-purpose registers.
func (p *program) gpStep() {
	a, b := p.gp(), p.gp()
	switch p.rand.IntN(12) {
	case 0:
		p.MOVQ(a, b)
	case 1, 2:
		p.MOVL(a.As32(), b.As32())
	case 3: // clears the upper half of a register that is only used once
		x := p.GP64()
		p.MOVL(a.As32(), x.As32())
		p.ADDQ(x, b)
	case 4:
		p.MOVW(a.As16(), b.As16())
	case 5:
		p.MOVB(a.As8L(), b.As8L())
	case 6: // only the low byte is written
		x := p.GP64()
		p.MOVB(a.As8L(), x.As8L())
		p.MOVBQZX(x.As8L(), b)
	case 7:
		p.emit([]string{"ADDL", "SUBL", "XORL", "ANDL"}, a.As32(), b.As32())
	case 8:
		p.emit([]string{"ADDQ", "SUBQ", "XORQ", "ANDQ"}, a, b)
	case 9: // always zero
		p.emit([]string{"XORQ", "SUBQ"}, a, a)
	case 10:
		p.LEAQ(operand.Mem{Base: a, Index: b, Scale: 4, Disp: 5}, p.gp())
	case 11:
		p.SHRL(operand.U8(p.rand.UintN(40)), a.As32())
	}
}

// fixedStep adds an instruction on general-purpose registers that uses the flags,
// memory or certain registers.
func (p *program) fixedStep() {
	a, b := p.gp(), p.gp()
	switch p.rand.IntN(9) {
	case 0:
		p.MOVQ(a, reg.RCX)
		p.SHLQ(reg.CL, b)
	case 1:
		lo, hi := p.GP64(), p.GP64()
		p.MOVQ(a, reg.RDX)
		p.MULXQ(b, lo, hi)
		p.gps[p.rand.IntN(len(p.gps))] = pick(p, []reg.GPVirtual{lo, hi})
	case 2:
		p.MOVQ(a, reg.RAX)
		p.MULQ(b)
		p.MOVQ(pick(p, []reg.Register{reg.RAX, reg.RDX}), p.gp())
	case 3:
		p.XCHGQ(a, b)
	case 4:
		p.MOVQ(a, reg.RAX)
		p.CMPXCHGQ(b, p.buf())
		p.MOVQ(reg.RAX, p.gp())
	case 5:
		p.CMPQ(a, b)
		if p.rand.IntN(2) == 0 {
			p.CMOVQCS(p.gp(), p.gp())
		} else {
			p.CMOVLCS(p.gp().As32(), p.gp().As32())
		}
	case 6: // zero or all ones
		p.CMPQ(a, b)
		x := p.gp()
		p.SBBQ(x, x)
	case 7:
		p.MOVQ(a, p.buf())
	case 8:
		p.MOVQ(p.buf(), a)
	}
}

// maskStep adds an instruction on mask registers.
func (p *program) maskStep() {
	a, b := p.mask(), p.mask()
	switch p.rand.IntN(5) {
	case 0:
		p.KMOVQ(p.gp(), a)
	case 1:
		p.KMOVB(p.gp().As32(), a)
	case 2:
		p.KMOVQ(a, p.gp())
	case 3:
		p.emit([]string{"KANDQ", "KXORQ", "KXNORQ"}, a, b, p.mask())
	case 4: // zero or all ones
		p.emit([]string{"KXORQ", "KXNORQ"}, a, a, b)
	}
}

// vecStep adds an instruction on vector registers.
func (p *program) vecStep() {
	view := pick(p, []func(reg.VecVirtual) operand.Op{
		func(r reg.VecVirtual) operand.Op { return r.AsX() },
		func(r reg.VecVirtual) operand.Op { return r.AsY() },
		func(r reg.VecVirtual) operand.Op { return r.AsZ() },
		func(r reg.VecVirtual) operand.Op { return r.AsZ() },
	})
	a, b, c := p.vec(), p.vec(), p.vec()
	switch p.rand.IntN(15) {
	case 0, 1:
		p.emit(masked("VMOVDQU64", "VMOVDQU8"), view(a), p.mask(), view(b))
	case 2:
		p.VMOVDQU64(view(a), view(b))
	case 3, 4:
		p.emit(masked("VPADDQ", "VPSUBQ", "VPXORQ", "VPANDNQ"), view(a), view(b), p.mask(), view(c))
	case 5, 6: // zero where the mask is set
		p.emit(masked("VPSUBQ", "VPXORQ", "VPANDNQ"), view(a), view(a), p.mask(), view(c))
	case 7:
		p.emit([]string{"VPSUBQ", "VPXORQ", "VPADDQ"}, view(a), view(a), view(c))
	case 8:
		p.VPTERNLOGQ(operand.U8(p.rand.UintN(256)), view(a), view(b), view(c))
	case 9: // zero or all ones
		p.VPTERNLOGQ(pick(p, []operand.U8{0, 0xff}), a, a, a)
	case 10:
		if p.rand.IntN(3) == 0 {
			b = a
		}
		ops := []operand.Op{a, b, p.mask()}
		if p.rand.IntN(2) == 0 {
			ops = append(ops, p.mask())
		}
		p.emit([]string{"VPCMPEQQ", "VPCMPEQB"}, ops...)
	case 11:
		p.emit(masked("VPBROADCASTQ"), p.gp(), p.mask(), view(a))
	case 12:
		p.VPERMI2Q(a, b, c)
	case 13:
		p.VINSERTI64X4(operand.U8(p.rand.UintN(2)), a.AsY(), b, c)
	case 14: // keeps the rest of the register
		p.emit([]string{"PXOR", "PADDQ", "MOVOU"}, a.AsX(), b.AsX())
	}
}

// gatherStep adds an instruction that moves the elements of a vector that are set in
// a mask.
func (p *program) gatherStep() {
	a, b := p.vec(), p.vec()
	mask := p.K()
	p.KMOVQ(p.mask(), mask)
	switch p.rand.IntN(4) {
	case 0:
		p.emit(masked("VPCOMPRESSQ"), a, mask, b)
	case 1, 2:
		if a == b { // which is an error
			b = p.ZMM()
		}
		loaded := p.K()
		p.KMOVQ(mask, loaded)
		p.VPGATHERQQ(operand.Mem{Base: p.state, Index: a, Scale: 8}, mask, b)
		if p.rand.IntN(2) == 0 { // only use what was loaded
			p.VMOVDQU64_Z(b, loaded, p.vec())
		}
	case 3:
		p.VPSCATTERQQ(a, mask, operand.Mem{Base: p.state, Index: b, Scale: 8})
	}
}
