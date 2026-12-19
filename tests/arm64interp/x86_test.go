package arm64interp

import (
	"math/bits"
	"strconv"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// x86Machine interprets the straight-line x86 instructions the generator emits.
// Reading a flag that no instruction has set panics.
type x86Machine struct {
	r              [16]uint64
	zf, sf, cf, of bool
	valid          bool
	slots          map[int]uint64
}

func immediate(op operand.Op) (int64, bool) {
	c, ok := op.(operand.Constant)
	if !ok {
		return 0, false
	}
	t := strings.TrimPrefix(c.Asm(), "$")
	if v, err := strconv.ParseInt(t, 0, 64); err == nil {
		return v, true
	}
	u, err := strconv.ParseUint(t, 0, 64)
	if err != nil {
		panic(err)
	}
	return int64(u), true
}

func family(op operand.Op) int { return int(op.(reg.Physical).PhysicalIndex()) }

func (m *x86Machine) read(op operand.Op, size int) uint64 {
	if v, ok := immediate(op); ok {
		if size == 8 && v >= 1<<31 && v < 1<<32 {
			v = int64(int32(uint32(v)))
		}
		return mask(uint64(v), size)
	}
	if mem, ok := op.(operand.Mem); ok {
		if mem.Index != nil || mem.Base.Asm() != "SP" {
			panic("mem")
		}
		return mask(m.slots[mem.Disp], size)
	}
	return mask(m.r[family(op)], size)
}

func mask(v uint64, size int) uint64 {
	if size >= 8 {
		return v
	}
	return v & (1<<(8*uint(size)) - 1)
}

func (m *x86Machine) write(op operand.Op, v uint64, size int) {
	if mem, ok := op.(operand.Mem); ok {
		if size != 8 {
			panic("slot size")
		}
		m.slots[mem.Disp] = v
		return
	}
	f := family(op)
	switch size {
	case 8:
		m.r[f] = v
	case 4:
		m.r[f] = v & 0xffffffff
	case 1:
		m.r[f] = m.r[f]&^0xff | v&0xff
	default:
		panic("size")
	}
}

func (m *x86Machine) szf(v uint64, size int) {
	v = mask(v, size)
	m.zf = v == 0
	m.sf = v>>(8*uint(size)-1)&1 == 1
	m.valid = true
}

func (m *x86Machine) cond(cc string) bool {
	if !m.valid {
		panic("x86: flags not valid")
	}
	switch cc {
	case "EQ":
		return m.zf
	case "NE":
		return !m.zf
	case "LT":
		return m.sf != m.of
	case "GE":
		return m.sf == m.of
	case "LE":
		return m.zf || m.sf != m.of
	case "GT":
		return !m.zf && m.sf == m.of
	case "CS":
		return m.cf
	case "CC":
		return !m.cf
	case "HI":
		return !m.cf && !m.zf
	case "LS":
		return m.cf || m.zf
	case "MI":
		return m.sf
	case "PL":
		return !m.sf
	}
	panic("cond " + cc)
}

//nolint:gocognit,gocyclo,maintidx // an interpreter's instruction switch; splitting it would only separate the cases.
func (m *x86Machine) step(i *ir.Instruction) {
	o := i.Operands
	op := i.Opcode
	size := 8
	switch op {
	case "MOVL", "ADDL", "SUBL", "ANDL", "ORL", "XORL", "SHLL", "SHRL", "SARL":
		size = 4
	}
	bitsN := uint(8 * size)
	sign := func(v uint64) bool { return v>>(bitsN-1)&1 == 1 }
	switch {
	case op == "MOVQ" || op == "MOVL":
		v, isImm := immediate(o[0])
		if isImm && op == "MOVQ" {
			if _, isMem := o[1].(operand.Mem); isMem {
				m.write(o[1], m.read(o[0], 8), 8) // sign-extended store
			} else {
				m.write(o[1], uint64(v), 8)
			}
			return
		}
		m.write(o[1], m.read(o[0], size), size)
	case op == "MOVBQZX":
		m.write(o[1], m.r[family(o[0])]&0xff, 8)
	case op == "ADDQ" || op == "ADDL":
		a, b := m.read(o[1], size), m.read(o[0], size)
		r := mask(a+b, size)
		m.cf = r < a
		m.of = sign(a) == sign(b) && sign(r) != sign(a)
		m.szf(r, size)
		m.write(o[1], r, size)
	case op == "SUBQ" || op == "SUBL" || op == "CMPQ":
		var a, b uint64
		if op == "CMPQ" {
			a, b = m.read(o[0], size), m.read(o[1], size)
		} else {
			a, b = m.read(o[1], size), m.read(o[0], size)
		}
		r := mask(a-b, size)
		m.cf = a < b
		m.of = sign(a) != sign(b) && sign(r) != sign(a)
		m.szf(r, size)
		if op != "CMPQ" {
			m.write(o[1], r, size)
		}
	case op == "ANDQ" || op == "ANDL" || op == "ORQ" || op == "ORL" || op == "XORQ" || op == "XORL" || op == "TESTQ":
		a, b := m.read(o[1], size), m.read(o[0], size)
		var r uint64
		switch op[:2] {
		case "AN", "TE":
			r = a & b
		case "OR":
			r = a | b
		default:
			r = a ^ b
		}
		m.cf, m.of = false, false
		m.szf(r, size)
		if op != "TESTQ" {
			m.write(o[1], r, size)
		}
	case op == "INCQ" || op == "DECQ":
		a := m.read(o[0], 8)
		var r uint64
		if op == "INCQ" {
			r = a + 1
			m.of = r == 1<<63
		} else {
			r = a - 1
			m.of = a == 1<<63
		}
		m.szf(r, 8)
		m.write(o[0], r, 8)
	case op == "NEGQ":
		m.write(o[0], -m.read(o[0], 8), 8)
		m.valid = false
	case op == "NOTQ":
		m.write(o[0], ^m.read(o[0], 8), 8)
	case op == "IMULQ":
		m.write(o[1], m.read(o[1], 8)*m.read(o[0], 8), 8)
		m.valid = false
	case op == "SHLQ" || op == "SHRQ" || op == "SARQ" || op == "SHLL" || op == "SHRL" || op == "SARL" || op == "ROLQ" || op == "RORQ":
		var c uint64
		if v, ok := immediate(o[0]); ok {
			c = uint64(v)
		} else {
			c = m.r[1] & 0xff
		}
		c &= uint64(bitsN - 1)
		a := m.read(o[1], size)
		var r uint64
		switch op[:3] {
		case "SHL":
			r = a << c
		case "SHR":
			r = a >> c
		case "SAR":
			if size == 8 {
				r = uint64(int64(a) >> c)
			} else {
				r = uint64(uint32(int32(uint32(a)) >> c))
			}
		case "ROL":
			r = bits.RotateLeft64(a, int(c))
		case "ROR":
			r = bits.RotateLeft64(a, -int(c))
		}
		m.write(o[1], mask(r, size), size)
		m.valid = false
	case op == "LEAQ":
		mem, ok := o[0].(operand.Mem)
		if !ok {
			panic("LEAQ without a memory operand")
		}
		v := m.r[family(mem.Base)] + uint64(int64(mem.Disp))
		if mem.Index != nil {
			v += m.r[family(mem.Index)] * uint64(mem.Scale)
		}
		m.write(o[1], v, 8)
	case strings.HasPrefix(op, "SET"):
		v := uint64(0)
		if m.cond(op[3:]) {
			v = 1
		}
		m.write(o[0], v, 1)
	case strings.HasPrefix(op, "CMOVQ"):
		if m.cond(op[5:]) {
			m.write(o[1], m.read(o[0], 8), 8)
		}
	case op == "RET":
	default:
		panic("x86 op " + op)
	}
}
