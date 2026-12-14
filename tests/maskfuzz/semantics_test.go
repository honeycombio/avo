package maskfuzz

import (
	"math/bits"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// semantics is what each instruction does.
var semantics = map[string]func(m *machine, i *ir.Instruction){
	"MOVQ":    moveInt(8, 8),
	"MOVL":    moveInt(4, 4),
	"MOVW":    moveInt(2, 2),
	"MOVB":    moveInt(1, 1),
	"MOVBQZX": moveInt(1, 8),
	"ADDQ":    binaryInt(func(a, b uint64) uint64 { return b + a }),
	"ADDL":    binaryInt(func(a, b uint64) uint64 { return b + a }),
	"SUBQ":    binaryInt(func(a, b uint64) uint64 { return b - a }),
	"SUBL":    binaryInt(func(a, b uint64) uint64 { return b - a }),
	"XORQ":    binaryInt(func(a, b uint64) uint64 { return b ^ a }),
	"XORL":    binaryInt(func(a, b uint64) uint64 { return b ^ a }),
	"ANDQ":    binaryInt(func(a, b uint64) uint64 { return b & a }),
	"ANDL":    binaryInt(func(a, b uint64) uint64 { return b & a }),
	"SHLQ":    binaryInt(func(a, b uint64) uint64 { return b << (a & 63) }),
	"SHRL":    binaryInt(func(a, b uint64) uint64 { return b >> (a & 31) }),
	"SBBQ": func(m *machine, i *ir.Instruction) {
		x := m.readInt(i.Operands[1], 8) - m.readInt(i.Operands[0], 8)
		if m.carry {
			x--
		}
		m.writeInt(i.Operands[1], x, 8)
	},
	"LEAQ": func(m *machine, i *ir.Instruction) {
		m.writeInt(i.Operands[1], m.address(i.Operands[0].(operand.Mem)), 8)
	},
	"MULQ": func(m *machine, i *ir.Instruction) {
		hi, lo := bits.Mul64(m.readInt(i.Operands[0], 8), m.readInt(reg.RAX, 8))
		m.writeInt(reg.RAX, lo, 8)
		m.writeInt(reg.RDX, hi, 8)
	},
	"MULXQ": func(m *machine, i *ir.Instruction) {
		hi, lo := bits.Mul64(m.readInt(i.Operands[0], 8), m.readInt(reg.RDX, 8))
		m.writeInt(i.Operands[1], lo, 8)
		m.writeInt(i.Operands[2], hi, 8)
	},
	"XCHGQ": func(m *machine, i *ir.Instruction) {
		a, b := m.readInt(i.Operands[0], 8), m.readInt(i.Operands[1], 8)
		m.writeInt(i.Operands[0], b, 8)
		m.writeInt(i.Operands[1], a, 8)
	},
	"CMPXCHGQ": func(m *machine, i *ir.Instruction) {
		dst, ax := m.readInt(i.Operands[1], 8), m.readInt(reg.RAX, 8)
		if dst == ax {
			m.writeInt(i.Operands[1], m.readInt(i.Operands[0], 8), 8)
		} else {
			m.writeInt(reg.RAX, dst, 8)
		}
	},
	"CMPQ": func(m *machine, i *ir.Instruction) {
		a, b := m.readInt(i.Operands[0], 8), m.readInt(i.Operands[1], 8)
		m.zero, m.carry = a == b, a < b
	},
	"DECQ": func(m *machine, i *ir.Instruction) {
		x := m.readInt(i.Operands[0], 8) - 1
		m.zero = x == 0
		m.writeInt(i.Operands[0], x, 8)
	},
	"CMOVQCS": conditionalMove(8),
	"CMOVLCS": conditionalMove(4),

	"KMOVQ":  moveInt(8, 8),
	"KMOVB":  moveInt(1, 8),
	"KANDQ":  binaryMask(func(a, b uint64) uint64 { return a & b }),
	"KXORQ":  binaryMask(func(a, b uint64) uint64 { return a ^ b }),
	"KXNORQ": binaryMask(func(a, b uint64) uint64 { return ^(a ^ b) }),
	"KORTESTQ": func(m *machine, i *ir.Instruction) {
		k := m.readInt(i.Operands[0], 8) | m.readInt(i.Operands[1], 8)
		m.zero, m.carry = k == 0, k == 1<<64-1
	},

	"MOVOU": func(m *machine, i *ir.Instruction) { m.write(i.Operands[1], m.read(i.Operands[0], 16), 16, false) },
	"PXOR":  legacyVector(func(a, b uint64) uint64 { return b ^ a }),
	"PADDQ": legacyVector(func(a, b uint64) uint64 { return b + a }),

	"VMOVDQU64": moveVector(8),
	"VMOVDQU8":  moveVector(1),
	"VPADDQ":    binaryVector(func(a, b uint64) uint64 { return b + a }),
	"VPSUBQ":    binaryVector(func(a, b uint64) uint64 { return b - a }),
	"VPXORQ":    binaryVector(func(a, b uint64) uint64 { return b ^ a }),
	"VPANDNQ":   binaryVector(func(a, b uint64) uint64 { return a &^ b }),
	"VPCMPEQQ":  compareVector(8),
	"VPCMPEQB":  compareVector(1),

	"VPTERNLOGQ":   ternaryLogic,
	"VPBROADCASTQ": broadcast,
	"VPERMI2Q":     permute,
	"VPCOMPRESSQ":  compress,
	"VINSERTI64X4": insert,
	"VPGATHERQQ":   gather,
	"VPSCATTERQQ":  scatter,
}

func moveInt(from, to int) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) { m.writeInt(i.Operands[1], m.readInt(i.Operands[0], from), to) }
}

func binaryInt(f func(a, b uint64) uint64) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		n := intSize(i.Opcode)
		m.writeInt(i.Operands[1], f(m.readInt(i.Operands[0], n), m.readInt(i.Operands[1], n)), n)
	}
}

func conditionalMove(n int) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		x := m.readInt(i.Operands[1], n)
		if m.carry {
			x = m.readInt(i.Operands[0], n)
		}
		m.writeInt(i.Operands[1], x, n)
	}
}

func binaryMask(f func(a, b uint64) uint64) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		m.writeInt(i.Operands[2], f(m.readInt(i.Operands[0], 8), m.readInt(i.Operands[1], 8)), 8)
	}
}

// legacyVector is for instructions that keep the rest of a wider register.
func legacyVector(f func(a, b uint64) uint64) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		m.write(i.Operands[1], words(f, m.read(i.Operands[0], 16), m.read(i.Operands[1], 16)), 16, false)
	}
}

// words applies a function to each word of two vectors.
func words(f func(a, b uint64) uint64, a, b value) value {
	var v value
	for w := range 8 {
		v.setWord(w, f(a.word(w), b.word(w)))
	}
	return v
}

// optional returns an operand if the instruction has more than others, or nil.
func optional(i *ir.Instruction, index, others int) operand.Op {
	if len(i.Operands) == others {
		return nil
	}
	return i.Operands[index]
}

func moveVector(element int) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		src, dst := i.Operands[0], i.Operands[len(i.Operands)-1]
		n := 0
		if r, ok := src.(reg.Register); ok {
			n = size(r)
		} else {
			n = size(dst)
		}
		m.writeMasked(i, optional(i, 1, 2), m.read(src, n), n, element)
	}
}

func binaryVector(f func(a, b uint64) uint64) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		n := size(i.Operands[0])
		m.writeMasked(i, optional(i, 2, 3), words(f, m.read(i.Operands[0], n), m.read(i.Operands[1], n)), n, 8)
	}
}

func compareVector(element int) func(m *machine, i *ir.Instruction) {
	return func(m *machine, i *ir.Instruction) {
		n := size(i.Operands[0])
		a, b := m.read(i.Operands[0], n), m.read(i.Operands[1], n)
		var k uint64
		for e := range n / element {
			if string(a[e*element:(e+1)*element]) == string(b[e*element:(e+1)*element]) {
				k |= 1 << e
			}
		}
		if mask := optional(i, 2, 3); mask != nil {
			k &= m.readInt(mask, 8)
		}
		m.writeInt(i.Operands[len(i.Operands)-1], k, 8)
	}
}

func ternaryLogic(m *machine, i *ir.Instruction) {
	n := size(i.Operands[3])
	table := m.readInt(i.Operands[0], 1)
	c, b, a := m.read(i.Operands[1], n), m.read(i.Operands[2], n), m.read(i.Operands[3], n)
	var v value
	for w := range 8 {
		var x uint64
		for j := range 64 {
			index := a.word(w)>>j&1<<2 | b.word(w)>>j&1<<1 | c.word(w)>>j&1
			x |= table >> index & 1 << j
		}
		v.setWord(w, x)
	}
	m.write(i.Operands[3], v, n, true)
}

func broadcast(m *machine, i *ir.Instruction) {
	var v value
	for w := range 8 {
		v.setWord(w, m.readInt(i.Operands[0], 8))
	}
	m.writeMasked(i, optional(i, 1, 2), v, size(i.Operands[len(i.Operands)-1]), 8)
}

// permute is for VPERMI2Q, which replaces the indexes by words of two vectors.
func permute(m *machine, i *ir.Instruction) {
	b, a, index := m.read(i.Operands[0], 64), m.read(i.Operands[1], 64), m.read(i.Operands[2], 64)
	var v value
	for w := range 8 {
		src := &a
		if index.word(w)&8 != 0 {
			src = &b
		}
		v.setWord(w, src.word(int(index.word(w)&7)))
	}
	m.write(i.Operands[2], v, 64, true)
}

func compress(m *machine, i *ir.Instruction) {
	src, k := m.read(i.Operands[0], 64), m.readInt(i.Operands[1], 8)
	var v value
	if !zeroing(i) {
		v = m.read(i.Operands[2], 64)
	}
	to := 0
	for w := range 8 {
		if k>>w&1 != 0 {
			v.setWord(to, src.word(w))
			to++
		}
	}
	m.write(i.Operands[2], v, 64, true)
}

func insert(m *machine, i *ir.Instruction) {
	half, v := m.read(i.Operands[1], 32), m.read(i.Operands[2], 64)
	copy(v[32*(m.readInt(i.Operands[0], 1)&1):], half[:32])
	m.write(i.Operands[3], v, 64, true)
}

func gather(m *machine, i *ir.Instruction) {
	src, mask, dst := i.Operands[0].(operand.Mem), i.Operands[1], i.Operands[2].(reg.Register)
	if dst.ID().IsPhysical() && dst.ID() == src.Index.ID() {
		panic("the destination of a gather is its index")
	}
	k, v, index := m.readInt(mask, 8), m.read(dst, 64), m.read(src.Index, 64)
	for w := range 8 {
		if k>>w&1 != 0 {
			x := m.load(m.elementAddress(src, index.word(w)), 8)
			v.setWord(w, x.word(0))
		}
	}
	m.write(dst, v, 64, true)
	m.writeInt(mask, 0, 8)
}

func scatter(m *machine, i *ir.Instruction) {
	src, mask, dst := i.Operands[0], i.Operands[1], i.Operands[2].(operand.Mem)
	k, v, index := m.readInt(mask, 8), m.read(src, 64), m.read(dst.Index, 64)
	for w := range 8 {
		if k>>w&1 != 0 {
			var x value
			x.setWord(0, v.word(w))
			m.store(m.elementAddress(dst, index.word(w)), x, 8)
		}
	}
	m.writeInt(mask, 0, 8)
}

// elementAddress returns the address of an element of a gather or scatter.
func (m *machine) elementAddress(o operand.Mem, index uint64) uint64 {
	scale := uint64(o.Scale)
	o.Index = nil
	return m.address(o) + index*scale
}
