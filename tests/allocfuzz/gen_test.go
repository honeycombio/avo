package allocfuzz

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/internal/inst"
	"github.com/honeycombio/avo/internal/test"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// The layout of the state that programs get, in bytes.
const (
	gpOffset      = 0
	vecOffset     = 128
	counterOffset = 960  // loop counters (see testdata/main.go)
	bufOffset     = 1024 // random values to read and write
	bufBlocks     = 60   // of 32 bytes; the rest is for indexes
)

// st points to the state. It is a register that can be encoded along with a high
// byte.
var st = reg.RDI

// Registers of the reference programs. The others are st, the stack pointer, the
// base pointer, and those that some instructions require: AX, CX, DX and X0.
var (
	referenceGP = []reg.GP{
		reg.RBX, reg.RSI, reg.R8, reg.R9, reg.R10, reg.R11, reg.R12, reg.R13, reg.R14,
	}
	referenceVec = []reg.Vec{
		reg.X1, reg.X2, reg.X3, reg.X4, reg.X5, reg.X6, reg.X7, reg.X8,
		reg.X9, reg.X10, reg.X11, reg.X12, reg.X13, reg.X14, reg.X15,
	}
)

// form is an instruction with the types of its operands.
type form struct {
	opcode string
	inst.Form
}

// findForms returns the forms that programs can use.
func findForms() []form {
	var fs []form
	for _, i := range inst.Instructions {
		if !test.Repeatable(i.Opcode) {
			continue
		}
		for _, f := range i.Forms {
			if test.CPUSupports(f.ISA) && !slices.ContainsFunc(f.Operands, unsupported) &&
				!slices.ContainsFunc(f.ImplicitOperands, func(o inst.ImplicitOperand) bool { return fixed[o.Register] == nil }) {
				fs = append(fs, form{i.Opcode, f})
			}
		}
	}
	return fs
}

// fixed is the registers that instructions require, by the name of the type.
var fixed = map[string]reg.Register{
	"al": reg.AL, "ax": reg.AX, "eax": reg.EAX, "rax": reg.RAX,
	"cl": reg.CL, "ecx": reg.ECX, "rcx": reg.RCX,
	"dx": reg.DX, "edx": reg.EDX, "rdx": reg.RDX,
	"xmm0": reg.X0,
}

func unsupported(o inst.Operand) bool {
	return fixed[o.Type] == nil && !slices.Contains([]string{
		"1", "3", "imm2u", "imm8", "imm16", "imm32", "imm64", "r8", "r16", "r32", "r64", "xmm", "ymm",
		"m", "m8", "m16", "m32", "m64", "m128", "m256",
	}, o.Type)
}

// program is a function under construction. It uses registers by their index.
type program struct {
	*build.Context

	rand     *rand.Rand
	forms    []form
	featured form // used more than others; another one for each seed in a row
	virtual  bool

	gp         []reg.GP
	vec        []reg.Vec
	gpDefined  []bool // whether something was written to them, on every path
	vecDefined []bool

	// Style, so that programs differ in more than their instructions.
	favored  []int // registers used more than others, so that values meet
	moves    int   // how many steps in 20 are moves
	highByte int   // the only register whose high byte is used, or negative
	lastGP   int   // the last register to be written by a move, whose value is often used next

	depth  int
	labels int
}

// newProgram builds the program of a seed, with virtual registers or as reference.
func newProgram(seed int64, fs []form, virtual bool) *program {
	r := rand.New(rand.NewSource(seed))
	p := &program{Context: build.NewContext(), rand: r, forms: fs, featured: fs[int(seed%int64(len(fs)))], virtual: virtual, gp: referenceGP, vec: referenceVec}
	name := "reference"
	if virtual {
		name = "program"
		p.gp, p.vec = nil, nil
		for range referenceGP {
			p.gp = append(p.gp, p.GP64())
		}
		for range referenceVec {
			p.vec = append(p.vec, p.YMM())
		}
	}
	p.gpDefined, p.vecDefined = make([]bool, len(p.gp)), make([]bool, len(p.vec))
	for range 2 + r.Intn(4) {
		p.favored = append(p.favored, r.Intn(len(p.gp)))
	}
	p.moves = 2 + r.Intn(6)
	p.highByte = -1
	if p.oneIn(3) {
		p.highByte = p.favored[0]
	}

	p.Function(fmt.Sprintf("%s%d", name, seed))
	p.SignatureExpr("func(st *[512]uint64)")
	p.MOVQ(operand.NewParamAddr("st", 0), st)
	p.XORL(reg.EAX, reg.EAX) // sets the flags
	p.steps(5 + r.Intn(35))
	p.store()
	p.RET()
	return p
}

// stateMem returns the memory at an offset into the state.
func stateMem(offset int) operand.Mem { return operand.Mem{Base: st, Disp: offset} }

// oneIn returns true once in n times.
func (p *program) oneIn(n int) bool { return p.rand.Intn(n) == 0 }

// store stores most registers, some only in part, so that avo can take the rest of
// them to be unused.
func (p *program) store() {
	for i, defined := range p.gpDefined {
		if !defined || p.oneIn(3) {
			continue
		}
		m := stateMem(gpOffset + 8*i)
		switch p.rand.Intn(5) {
		case 0:
			p.MOVL(p.gp[i].As32(), m)
		case 1:
			p.MOVB(p.gp[i].As8(), m)
		default:
			p.MOVQ(p.gp[i].As64(), m)
		}
	}
	for i, defined := range p.vecDefined {
		if !defined || p.oneIn(3) {
			continue
		}
		m := stateMem(vecOffset + 32*i)
		if p.oneIn(2) {
			p.MOVOU(p.vec[i].AsX(), m)
		} else {
			p.VMOVDQU(p.vec[i].AsY(), m)
		}
	}
}

// anyGP returns a register to write all of.
func (p *program) anyGP() int {
	if p.oneIn(3) {
		return p.rand.Intn(len(p.gp))
	}
	return p.favored[p.rand.Intn(len(p.favored))]
}

// definedGP returns a register that holds a value.
func (p *program) definedGP() int {
	i := p.anyGP()
	if p.oneIn(2) {
		i = p.lastGP
	}
	p.defineGP(i)
	return i
}

func (p *program) defineGP(i int) {
	if !p.gpDefined[i] {
		p.MOVQ(stateMem(bufOffset+8*p.rand.Intn(128)), p.gp[i].As64())
		p.gpDefined[i] = true
	}
}

// anyVec returns a vector register to write all of.
func (p *program) anyVec() int {
	if p.oneIn(3) {
		return p.rand.Intn(len(p.vec))
	}
	return p.rand.Intn(4)
}

// definedVec returns a vector register that holds a value.
func (p *program) definedVec() int {
	i := p.anyVec()
	if !p.vecDefined[i] {
		p.VMOVDQU(stateMem(bufOffset+32*p.rand.Intn(bufBlocks)), p.vec[i].AsY())
		p.vecDefined[i] = true
	}
	return i
}

// mem returns aligned memory in the buffer.
func (p *program) mem() operand.Mem {
	m := stateMem(bufOffset + 32*p.rand.Intn(bufBlocks))
	switch p.rand.Intn(4) {
	case 0: // with an index
		i := p.definedGP()
		p.ANDL(operand.U32(32), p.gp[i].As32())
		m.Index, m.Scale = p.gp[i].As64(), uint8(1+p.rand.Intn(2))
	case 1: // with another base
		i := p.anyGP()
		p.LEAQ(m, p.gp[i].As64())
		p.gpDefined[i] = true
		return operand.Mem{Base: p.gp[i].As64()}
	}
	return m
}

func (p *program) steps(n int) {
	for range n {
		switch k := p.rand.Intn(20); {
		case k < p.moves:
			p.move()
		case k == 17 && p.highByte >= 0:
			p.high()
		case k == 18 && p.depth < 2:
			p.branch()
		case k == 19 && p.depth < 2:
			p.loop()
		case k >= 13:
			p.instruction(p.featured)
		default:
			p.instruction(p.forms[p.rand.Intn(len(p.forms))])
		}
	}
}

func (p *program) newLabel() string {
	p.labels++
	return fmt.Sprintf("l%d", p.labels)
}

// branch adds steps that may be skipped.
func (p *program) branch() {
	label := p.newLabel()
	p.TESTB(operand.U8(1<<p.rand.Intn(7)), p.gp[p.definedGP()].As8())
	p.JEQ(operand.LabelRef(label))
	gp, vec := slices.Clone(p.gpDefined), slices.Clone(p.vecDefined)
	p.depth++
	p.steps(1 + p.rand.Intn(6))
	p.depth--
	p.gpDefined, p.vecDefined = gp, vec
	p.Label(label)
	p.move() // two labels in a row are an error
}

// loop adds steps that run two or three times.
func (p *program) loop() {
	label := p.newLabel()
	counter := stateMem(counterOffset + 8*p.depth)
	p.MOVQ(operand.U32(uint32(2+p.rand.Intn(2))), counter) //nolint:gosec // G115: 2 or 3
	p.Label(label)
	p.depth++
	p.steps(1 + p.rand.Intn(6))
	p.depth--
	p.DECQ(counter)
	p.JNE(operand.LabelRef(label))
}

// move adds a move between registers, which the allocator may turn into one from a
// register to itself, or a gather, whose registers have to differ.
func (p *program) move() {
	switch p.rand.Intn(8) {
	case 0, 1, 2:
		a, b := p.definedGP(), p.anyGP()
		p.MOVL(p.gp[a].As32(), p.gp[b].As32())
		p.moved(a, b)
	case 3:
		a, b := p.definedGP(), p.anyGP()
		p.MOVQ(p.gp[a].As64(), p.gp[b].As64())
		p.moved(a, b)
	case 4:
		a, b := p.definedGP(), p.definedGP()
		p.MOVW(p.gp[a].As16(), p.gp[b].As16())
	case 5:
		a, b := p.definedVec(), p.definedVec()
		p.MOVQ(p.vec[a].AsX(), p.vec[b].AsX())
	case 6:
		a, b := p.definedVec(), p.anyVec()
		p.VMOVDQU(p.vec[a].AsX(), p.vec[b].AsX())
		p.vecDefined[b] = true
	case 7:
		index, mask, dst := p.definedVec(), p.definedVec(), p.definedVec()
		if index == mask || mask == dst || index == dst {
			return
		}
		x := p.vec[index].AsX()
		p.VPSRLQ(operand.U8(60), x, x)
		m := stateMem(bufOffset)
		m.Index, m.Scale = x, 8
		p.VPGATHERQQ(p.vec[mask].AsX(), m, p.vec[dst].AsX())
	}
}

// moved records a move between two registers. Often the first is not used anymore,
// so that the allocator can give both the same one.
func (p *program) moved(from, to int) {
	if p.oneIn(2) {
		p.gpDefined[from] = false
	}
	p.gpDefined[to] = true
	p.lastGP = to
}

// high adds an instruction that uses the high byte of a register. Most registers
// of the reference have none, so that rotates the register to use the low byte of
// AX, with an instruction that leaves the flags alone.
func (p *program) high() {
	p.defineGP(p.highByte)
	x := p.gp[p.highByte]
	var b reg.Register = reg.AL
	if p.virtual {
		b = x.As8H()
	} else {
		p.RORXQ(operand.U8(8), x.As64(), reg.RAX)
	}
	written := false
	switch p.rand.Intn(6) {
	case 0:
		i := p.anyGP()
		p.MOVBLZX(b, p.gp[i].As32())
		p.gpDefined[i] = true
	case 1:
		p.MOVB(b, stateMem(bufOffset+p.rand.Intn(1024)))
	case 2:
		p.XORB(b, p.gp[p.definedLowGP()].As8())
	case 3:
		p.MOVB(stateMem(bufOffset+p.rand.Intn(1024)), b)
		written = true
	case 4:
		p.ADDB(operand.U8(uint8(p.rand.Intn(128))), b) //nolint:gosec // G115: less than 128
		written = true
	case 5:
		p.MOVB(p.gp[p.definedLowGP()].As8(), b)
		written = true
	}
	if written && !p.virtual {
		p.RORXQ(operand.U8(56), reg.RAX, x.As64())
	}
}

// definedLowGP returns a register that holds a value, always of the same two. Only
// four can be used as a byte along with a high byte.
func (p *program) definedLowGP() int {
	i := p.favored[p.rand.Intn(2)]
	p.defineGP(i)
	return i
}

// instruction adds an instruction with random operands. It sets the registers it
// requires before, and copies those it writes after.
func (p *program) instruction(f form) {
	var ops []operand.Op
	var written []*bool // whether its operands are defined, which they are after it
	var source *int     // vector register to use for all operands that are read, if any
	if p.oneIn(3) {
		i := p.definedVec()
		source = &i
	}
	implicit := slices.Clone(f.ImplicitOperands)
	for _, o := range f.Operands {
		var op operand.Op
		var defined *bool
		switch t := o.Type; {
		case fixed[t] != nil:
			op = fixed[t]
			implicit = append(implicit, inst.ImplicitOperand{Register: t, Action: o.Action})
		case strings.HasPrefix(t, "r"):
			op, defined = p.gpOperand(o)
		case t == "xmm" || t == "ymm":
			op, defined = p.vecOperand(o, strings.HasPrefix(f.opcode, "V"), source)
		default:
			op = p.memOrImm(t)
		}
		ops = append(ops, op)
		if defined != nil && o.Action.Write() {
			written = append(written, defined)
		}
	}

	for _, o := range implicit {
		if o.Action.Read() {
			p.setFixed(fixed[o.Register])
		}
	}
	p.emit(f.opcode, ops)
	for _, defined := range written {
		*defined = true
	}
	for _, o := range implicit {
		if o.Action.Write() {
			p.copyFixed(fixed[o.Register])
		}
	}
}

// gpOperand returns a general-purpose register for an operand, and whether it is
// defined. It has to be if the instruction reads any of it, or leaves some as it was.
func (p *program) gpOperand(o inst.Operand) (reg.Register, *bool) {
	var i int
	if o.Action.Read() || o.Type == "r8" || o.Type == "r16" {
		i = p.definedGP()
	} else {
		i = p.anyGP()
	}
	g := p.gp[i]
	r := map[string]reg.Register{"r8": g.As8(), "r16": g.As16(), "r32": g.As32(), "r64": g.As64()}[o.Type]
	return r, &p.gpDefined[i]
}

// vecOperand is like gpOperand for a vector register. Instructions with a VEX prefix
// leave nothing as it was. It returns the source, if any, for operands that are read.
func (p *program) vecOperand(o inst.Operand, vex bool, source *int) (reg.Register, *bool) {
	var i int
	switch {
	case o.Action.Read() && source != nil:
		i = *source
	case o.Action.Read() || !vex:
		i = p.definedVec()
	default:
		i = p.anyVec()
	}
	if o.Type == "ymm" {
		return p.vec[i].AsY(), &p.vecDefined[i]
	}
	return p.vec[i].AsX(), &p.vecDefined[i]
}

// memOrImm returns an operand of a type that is not a register.
func (p *program) memOrImm(typ string) operand.Op {
	switch typ {
	case "1", "3":
		return operand.U8(typ[0] - '0')
	case "imm2u":
		return operand.U8(p.rand.Uint32() % 4)
	case "imm8":
		return operand.U8(p.rand.Uint32() % (1 << 7))
	case "imm16":
		return operand.U16(p.rand.Uint32() % (1 << 15))
	case "imm32":
		return operand.U32(p.rand.Uint32() % (1 << 31))
	case "imm64":
		return operand.U64(p.rand.Uint64())
	}
	return p.mem()
}

// setFixed sets all of a register that an instruction requires.
func (p *program) setFixed(r reg.Register) {
	if g, ok := r.(reg.GP); ok {
		p.MOVQ(p.gp[p.definedGP()].As64(), g.As64())
		return
	}
	p.MOVOU(p.vec[p.definedVec()].AsX(), r)
}

// copyFixed copies what an instruction wrote to a register that it requires.
func (p *program) copyFixed(r reg.Register) {
	g, ok := r.(reg.GP)
	if !ok {
		p.MOVOU(r, p.vec[p.definedVec()].AsX())
		return
	}
	dst := p.gp[p.definedGP()]
	switch r.Size() {
	case 1:
		p.MOVB(r, dst.As8())
	case 2:
		p.MOVW(r, dst.As16())
	default:
		p.MOVQ(g.As64(), dst.As64())
	}
}

// emit adds an instruction, given its name.
func (p *program) emit(opcode string, ops []operand.Op) {
	args := make([]reflect.Value, len(ops))
	for i := range ops {
		args[i] = reflect.ValueOf(&ops[i]).Elem()
	}
	reflect.ValueOf(p.Context).MethodByName(opcode).Call(args)
}
