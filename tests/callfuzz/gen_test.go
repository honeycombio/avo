package callfuzz

import (
	"fmt"
	"math/rand"
	"slices"

	"github.com/honeycombio/avo/attr"
	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// registers may pass values. The state has a word for each, and another that programs
// use for everything else.
var registers = []reg.GPPhysical{reg.RAX, reg.RCX, reg.RDX, reg.RBX, reg.RSI, reg.R8, reg.R9}

// st points to the state in all functions of a program.
var st = reg.RDI

// program is a function under construction, with the functions it calls.
type program struct {
	*build.Context

	rand   *rand.Rand
	name   string
	want   [8]uint64 // what it should leave in the state
	live   []reg.GPVirtual
	labels int
}

// newProgram builds the program of a seed.
func newProgram(seed int64) *program {
	p := &program{Context: build.NewContext(), rand: rand.New(rand.NewSource(seed)), name: fmt.Sprintf("program%d", seed)}
	store, results := p.name+"store<>", p.name+"results<>"

	p.Function(p.name)
	p.Attributes(attr.NOSPLIT)
	p.SignatureExpr("func(st *[8]uint64)")
	p.NoLocalPointers()
	p.AllocLocal(8)
	p.MOVQ(operand.NewParamAddr("st", 0), st)
	passed := p.setRegisters()
	switch p.rand.Intn(3) {
	case 0: // arguments of a call
		p.CALL(function(store))
		p.RET()
	case 1: // arguments of a tail call
		p.JMP(function(store))
	case 2: // results of a call, which are arguments of the next
		p.CALL(function(results))
		p.JMP(function(store))
		p.InternalFunction(p.name + "results")
		p.Attributes(attr.NOSPLIT)
		passed = p.setRegisters()
		p.RET()
	}

	p.InternalFunction(p.name + "store")
	p.Attributes(attr.NOSPLIT)
	for range p.rand.Intn(4) { // before it uses its arguments
		x := p.GP64()
		p.MOVQ(p.imm(), x)
		p.MOVQ(x, p.other())
	}
	for _, r := range passed {
		p.MOVQ(registers[r], operand.Mem{Base: st, Disp: 8 * r})
	}
	p.RET()
	return p
}

// function returns the operand to call or jump to a function.
func function(name string) operand.Op { return operand.LabelRef(name + "(SB)") }

// other returns the word of the state that is not checked.
func (p *program) other() operand.Mem { return operand.Mem{Base: st, Disp: 8 * len(registers)} }

// imm returns a random positive value.
func (p *program) imm() operand.U32 { return operand.U32(uint32(p.rand.Int31())) }

// setRegisters sets some registers, by their index, to the values that the program
// should leave. Before and in between, virtual registers come and go.
func (p *program) setRegisters() []int {
	passed := p.rand.Perm(len(registers))[:1+p.rand.Intn(len(registers)-1)]
	p.want = [8]uint64{}
	p.live = nil
	todo := slices.Clone(passed)
	for n := 4 + p.rand.Intn(12); n > 0 || len(todo) > 0; n-- {
		if p.rand.Intn(6) == 0 && len(todo) > 0 {
			p.set(todo[0])
			todo = todo[1:]
			continue
		}
		p.useVirtual()
	}
	return passed
}

// set sets a register to a value that the program should leave.
func (p *program) set(r int) {
	v := p.imm()
	p.want[r] = uint64(v)
	switch p.rand.Intn(3) {
	case 0: // the allocator may use the same register for both
		x := p.GP64()
		p.MOVQ(v, x)
		p.MOVQ(x, registers[r])
	case 1:
		p.MOVL(v, registers[r].As32())
	case 2:
		p.MOVQ(v, registers[r])
	}
}

// useVirtual adds an instruction or two that use virtual registers.
func (p *program) useVirtual() {
	if len(p.live) == 0 || len(p.live) < 4 && p.rand.Intn(3) == 0 {
		x := p.GP64()
		p.MOVQ(p.imm(), x)
		p.live = append(p.live, x)
		return
	}
	i := p.rand.Intn(len(p.live))
	x := p.live[i]
	switch p.rand.Intn(3) {
	case 0:
		p.ADDQ(operand.U8(3), x)
	case 1: // last use
		p.MOVQ(x, p.other())
		p.live = slices.Delete(p.live, i, i+1)
	case 2: // in a branch
		p.labels++
		label := fmt.Sprintf("l%d", p.labels)
		p.TESTQ(x, x)
		p.JEQ(operand.LabelRef(label))
		y := p.GP64()
		p.MOVQ(x, y)
		p.MOVQ(y, p.other())
		p.Label(label)
		p.INCQ(x) // two labels in a row are an error
	}
}
