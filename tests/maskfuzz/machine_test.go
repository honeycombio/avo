package maskfuzz

import (
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// value is the contents of a register, or an operand extended with zeros.
type value [64]byte

func (v *value) word(i int) uint64       { return binary.LittleEndian.Uint64(v[8*i:]) }
func (v *value) setWord(i int, x uint64) { binary.LittleEndian.PutUint64(v[8*i:], x) }

// stateAddress is the address of the state that programs get.
const stateAddress = 0x7000000

// machine is the state of a program as it runs.
type machine struct {
	registers map[reg.ID]*value
	memory    map[uint64]byte // what was written; the rest depends on the seed
	seed      uint64
	carry     bool
	zero      bool

	// undefined returns what is in a register that nothing has written to.
	undefined func(reg.ID) *value
}

func newMachine(seed uint64) *machine {
	return &machine{registers: map[reg.ID]*value{}, memory: map[uint64]byte{}, seed: seed}
}

// execute runs an instruction. If it is a branch, it returns whether that is taken.
func (m *machine) execute(i *ir.Instruction) bool {
	switch i.Opcode {
	case "JMP":
		return true
	case "JCS":
		return m.carry
	case "JEQ":
		return m.zero
	}
	execute, ok := semantics[i.Opcode]
	if !ok {
		panic("no semantics for " + i.Opcode)
	}
	execute(m, i)
	return false
}

// register returns the contents of a register.
func (m *machine) register(id reg.ID) *value {
	if v := m.registers[id]; v != nil {
		return v
	}
	return m.undefined(id)
}

// address returns the address of a memory operand.
func (m *machine) address(o operand.Mem) uint64 {
	a := uint64(int64(o.Disp))
	if o.Base != nil {
		a += m.register(o.Base.ID()).word(0)
	}
	if o.Index != nil {
		a += m.register(o.Index.ID()).word(0) * uint64(o.Scale)
	}
	return a
}

// load returns n bytes of memory.
func (m *machine) load(address uint64, n int) value {
	var v value
	for i := range v[:n] {
		a := address + uint64(i)
		b, ok := m.memory[a]
		if !ok {
			b = initialByte(a, m.seed)
		}
		v[i] = b
	}
	return v
}

// initialByte returns what memory contains if nothing was written to it.
func initialByte(address, seed uint64) byte {
	x := address*0x9e3779b97f4a7c15 ^ seed
	x ^= x >> 29
	x *= 0xbf58476d1ce4e5b9
	if x>>20&7 == 0 {
		return 0
	}
	return byte(x >> 56)
}

// store writes n bytes to memory.
func (m *machine) store(address uint64, v value, n int) {
	for i, b := range v[:n] {
		m.memory[address+uint64(i)] = b
	}
}

// read returns an operand of n bytes.
func (m *machine) read(o operand.Op, n int) value {
	var v value
	switch o := o.(type) {
	case reg.Register:
		r := m.register(o.ID())
		copy(v[:n], r[:n])
	case operand.Mem:
		if o.Symbol.Name != "" { // the only argument
			v.setWord(0, stateAddress)
			break
		}
		v = m.load(m.address(o), n)
	case operand.U8:
		v.setWord(0, uint64(o))
	case operand.U32:
		v.setWord(0, uint64(o))
	default:
		panic(fmt.Sprintf("operand of type %T", o))
	}
	return v
}

// write writes n bytes to an operand. The rest of a register is either cleared or kept.
func (m *machine) write(o operand.Op, v value, n int, clearRest bool) {
	switch o := o.(type) {
	case reg.Register:
		x := value{}
		if !clearRest {
			x = *m.register(o.ID())
		}
		copy(x[:n], v[:n])
		m.registers[o.ID()] = &x
	case operand.Mem:
		m.store(m.address(o), v, n)
	default:
		panic(fmt.Sprintf("destination of type %T", o))
	}
}

// readInt returns an operand of up to 8 bytes.
func (m *machine) readInt(o operand.Op, n int) uint64 {
	v := m.read(o, n)
	return v.word(0)
}

// writeInt writes an operand of up to 8 bytes. Writing 4 clears the upper half of a
// general-purpose register.
func (m *machine) writeInt(o operand.Op, x uint64, n int) {
	var v value
	if _, ok := o.(reg.Register); ok && n == 4 {
		x, n = uint64(uint32(x)), 8 //nolint:gosec // G115: intended
	}
	v.setWord(0, x)
	m.write(o, v, n, false)
}

// writeMasked writes a vector of n bytes, with elements of size bytes. If there is a
// mask, the instruction zeroes or keeps those that are not set in it.
func (m *machine) writeMasked(i *ir.Instruction, mask operand.Op, v value, n, size int) {
	dst := i.Operands[len(i.Operands)-1]
	if mask != nil {
		if mask == reg.K0 {
			panic("K0 means that there is no mask")
		}
		k := m.readInt(mask, 8)
		var rest value
		if !zeroing(i) {
			rest = m.read(dst, n)
		}
		for e := range n / size {
			if k>>e&1 == 0 {
				copy(v[e*size:(e+1)*size], rest[e*size:])
			}
		}
	}
	m.write(dst, v, n, true)
}

// zeroing reports whether an instruction clears elements that are not in its mask.
func zeroing(i *ir.Instruction) bool {
	return len(i.Suffixes) > 0 && i.Suffixes[len(i.Suffixes)-1] == "Z"
}

// size returns the size of a register operand in bytes.
func size(o operand.Op) int { return int(o.(reg.Register).Size()) }

// intSize returns the size of the operands of an instruction, given by a suffix.
func intSize(opcode string) int {
	if strings.HasSuffix(opcode, "L") {
		return 4
	}
	return 8
}
