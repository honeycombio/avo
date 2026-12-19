package arm64interp

import (
	"math/rand"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// generator adds random straight-line instructions to a function.
type generator struct {
	*build.Context
	rnd   *rand.Rand
	pool  []reg.GPPhysical
	slots []operand.Mem
	fl    bool
}

func (g *generator) gp() reg.GPPhysical { return g.pool[g.rnd.Intn(len(g.pool))] }
func (g *generator) imm() operand.Constant {
	switch g.rnd.Intn(6) {
	case 0:
		return operand.U32(uint32(g.rnd.Intn(16)))
	case 1:
		return operand.U32(0xff)
	case 2:
		return operand.U32(0x80000000)
	case 3:
		return operand.U32(0xffffffff)
	case 4:
		return operand.U32(uint32(g.rnd.Intn(1 << 20)))
	}
	return operand.U32(g.rnd.Uint32())
}

func (g *generator) arith(op string, src, dst operand.Op) {
	switch op {
	case "ADDQ":
		g.ADDQ(src, dst)
	case "SUBQ":
		g.SUBQ(src, dst)
	case "ANDQ":
		g.ANDQ(src, dst)
	case "ORQ":
		g.ORQ(src, dst)
	case "XORQ":
		g.XORQ(src, dst)
	case "ADDL":
		g.ADDL(src, dst)
	case "SUBL":
		g.SUBL(src, dst)
	case "ANDL":
		g.ANDL(src, dst)
	case "ORL":
		g.ORL(src, dst)
	case "XORL":
		g.XORL(src, dst)
	}
}

var (
	quadOps = []string{"ADDQ", "SUBQ", "ANDQ", "ORQ", "XORQ"}
	longOps = []string{"ADDL", "SUBL", "ANDL", "ORL", "XORL"}
)

func (g *generator) randArith() {
	t := g.gp()
	if g.rnd.Intn(3) == 0 {
		var src operand.Op = g.gp().As32()
		if g.rnd.Intn(3) == 0 {
			src = g.imm()
		}
		g.arith(longOps[g.rnd.Intn(5)], src, t.As32())
	} else {
		var src operand.Op = g.gp()
		switch g.rnd.Intn(5) {
		case 0:
			src = g.imm()
		case 1:
			src = g.slots[g.rnd.Intn(len(g.slots))]
		}
		g.arith(quadOps[g.rnd.Intn(5)], src, t)
	}
	g.fl = true
}

var conditions = []string{"EQ", "NE", "LT", "GE", "LE", "GT", "CS", "CC", "HI", "LS", "MI", "PL"}

func (g *generator) consumer() {
	cc := conditions[g.rnd.Intn(len(conditions))]
	if g.rnd.Intn(2) == 0 {
		r := g.gp().As8()
		switch cc {
		case "EQ":
			g.SETEQ(r)
		case "NE":
			g.SETNE(r)
		case "LT":
			g.SETLT(r)
		case "GE":
			g.SETGE(r)
		case "LE":
			g.SETLE(r)
		case "GT":
			g.SETGT(r)
		case "CS":
			g.SETCS(r)
		case "CC":
			g.SETCC(r)
		case "HI":
			g.SETHI(r)
		case "LS":
			g.SETLS(r)
		case "MI":
			g.SETMI(r)
		case "PL":
			g.SETPL(r)
		}
		return
	}
	a, b := g.gp(), g.gp()
	switch cc {
	case "EQ":
		g.CMOVQEQ(a, b)
	case "NE":
		g.CMOVQNE(a, b)
	case "LT":
		g.CMOVQLT(a, b)
	case "GE":
		g.CMOVQGE(a, b)
	case "LE":
		g.CMOVQLE(a, b)
	case "GT":
		g.CMOVQGT(a, b)
	case "CS":
		g.CMOVQCS(a, b)
	case "CC":
		g.CMOVQCC(a, b)
	case "HI":
		g.CMOVQHI(a, b)
	case "LS":
		g.CMOVQLS(a, b)
	case "MI":
		g.CMOVQMI(a, b)
	case "PL":
		g.CMOVQPL(a, b)
	}
}

func (g *generator) slotIdiom() {
	s := g.slots[g.rnd.Intn(len(g.slots))]
	a, t := g.gp(), g.gp()
	if g.rnd.Intn(4) != 0 {
		g.MOVQ(s, a)
	}
	if g.rnd.Intn(5) == 0 {
		g.instruction()
	}
	g.MOVQ(a, t)
	if g.rnd.Intn(4) == 0 {
		g.instruction()
	}
	var src operand.Op = g.gp()
	switch g.rnd.Intn(5) {
	case 0:
		src = g.imm()
	case 1:
		src = g.slots[g.rnd.Intn(len(g.slots))]
	case 2:
		src = a
	}
	if g.rnd.Intn(4) == 0 {
		if r, ok := src.(reg.GPPhysical); ok {
			src = r.As32()
		} else {
			src = g.imm()
		}
		g.arith(longOps[g.rnd.Intn(5)], src, t.As32())
	} else {
		g.arith(quadOps[g.rnd.Intn(5)], src, t)
	}
	g.fl = true
	if g.rnd.Intn(4) == 0 {
		g.instruction()
	}
	if g.rnd.Intn(4) != 0 {
		if g.rnd.Intn(3) == 0 {
			s = g.slots[g.rnd.Intn(len(g.slots))]
		}
		g.MOVQ(t, s)
	}
}

// step adds an instruction, or a short sequence that uses a stack slot.
func (g *generator) step() {
	if g.rnd.Intn(3) == 0 {
		g.slotIdiom()
		return
	}
	g.instruction()
}

// shift adds a shift or rotate, by a constant or by CL.
func (g *generator) shift() {
	t := g.gp()
	var c operand.Op = operand.U8(uint8(g.rnd.Intn(70)))
	if g.rnd.Intn(2) == 0 {
		c = reg.CL
	}
	switch g.rnd.Intn(8) {
	case 0:
		g.SHLQ(c, t)
	case 1:
		g.SHRQ(c, t)
	case 2:
		g.SARQ(c, t)
	case 3:
		g.SHLL(c, t.As32())
	case 4:
		g.SHRL(c, t.As32())
	case 5:
		g.SARL(c, t.As32())
	case 6:
		g.ROLQ(c, t)
	case 7:
		g.RORQ(c, t)
	}
	g.fl = false
}

// instruction adds one random instruction.
func (g *generator) instruction() {
	switch k := g.rnd.Intn(40); {
	case k < 10:
		a, b := g.gp(), g.gp()
		g.MOVQ(a, b)
	case k < 20:
		g.randArith()
	case k < 22:
		g.MOVQ(g.imm(), g.gp())
	case k < 24:
		g.MOVQ(g.slots[g.rnd.Intn(len(g.slots))], g.gp())
	case k < 26:
		if g.rnd.Intn(4) == 0 {
			g.MOVQ(g.imm(), g.slots[g.rnd.Intn(len(g.slots))])
		} else {
			g.MOVQ(g.gp(), g.slots[g.rnd.Intn(len(g.slots))])
		}
	case k < 27:
		var src operand.Op = g.gp()
		if g.rnd.Intn(3) == 0 {
			src = g.imm()
		}
		g.arith(quadOps[g.rnd.Intn(5)], src, g.slots[g.rnd.Intn(len(g.slots))])
		g.fl = true
	case k < 30:
		g.shift()
	case k < 32:
		g.IMULQ(g.gp(), g.gp())
		g.fl = false
		if g.rnd.Intn(2) == 0 {
			g.ADDQ(g.gp(), g.gp())
			g.fl = true
		}
	case k < 33:
		switch g.rnd.Intn(4) {
		case 0:
			g.INCQ(g.gp())
			g.fl = true
		case 1:
			g.DECQ(g.gp())
			g.fl = true
		case 2:
			g.NEGQ(g.gp())
			g.fl = false
		case 3:
			g.NOTQ(g.gp())
		}
	case k < 35:
		if g.rnd.Intn(2) == 0 {
			g.CMPQ(g.gp(), g.gp())
		} else {
			g.TESTQ(g.gp(), g.gp())
		}
		g.fl = true
	case k < 38:
		if g.fl {
			g.consumer()
		}
	case k < 39:
		r := g.gp()
		g.MOVBQZX(r.As8(), g.gp())
	default:
		m := operand.Mem{Base: g.gp(), Disp: g.rnd.Intn(64) - 32}
		if g.rnd.Intn(2) == 0 {
			m.Index, m.Scale = g.gp(), uint8(1<<g.rnd.Intn(4))
		}
		g.LEAQ(m, g.gp())
	}
}

// program returns a function of random instructions that ends by folding every
// register and slot into R15, so that one register holds a digest of the state.
func program(seed int64) *build.Context {
	rnd := rand.New(rand.NewSource(seed))
	all := []reg.GPPhysical{reg.RAX, reg.RCX, reg.RDX, reg.RBX, reg.RSI, reg.RDI, reg.R8, reg.R9}
	n := 3 + rnd.Intn(5)
	rnd.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	ctx := build.NewContext()
	ctx.Function("f")
	ctx.SignatureExpr("func()")
	g := &generator{Context: ctx, rnd: rnd, pool: all[:n]}
	for i := 0; i < 3; i++ {
		g.slots = append(g.slots, ctx.AllocLocal(8))
	}
	for _, s := range g.slots {
		g.MOVQ(g.gp(), s)
	}
	for i, steps := 0, 4+rnd.Intn(24); i < steps; i++ {
		g.step()
	}
	// Fold every register and slot into R15, whose web is live on entry and so
	// is never coalesced: a dead definition may otherwise vanish.
	for _, r := range all[:n] {
		g.ROLQ(operand.U8(7), reg.R15)
		g.XORQ(r, reg.R15)
	}
	for _, s := range g.slots {
		g.ROLQ(operand.U8(7), reg.R15)
		g.XORQ(s, reg.R15)
	}
	ctx.RET()
	return ctx
}
