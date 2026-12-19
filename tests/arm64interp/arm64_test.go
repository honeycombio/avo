package arm64interp

import (
	"math/bits"
	"strconv"
	"strings"
)

// armRegs maps an x86 register family (the index of the register) to the arm64
// register the printer gives it.
var armRegs = map[int]string{
	0: "R0", 1: "R1", 2: "R2", 3: "R3", 5: "R4", 6: "R5", 7: "R6",
	8: "R7", 9: "R8", 10: "R9", 11: "R10", 12: "R11", 13: "R12", 14: "R13", 15: "R14",
}

// arm64Machine interprets the text the printer produces, for the arm64
// instructions it uses for the generated programs. It panics on any other.
type arm64Machine struct {
	r          map[string]uint64
	n, z, c, v bool
	mem        map[string]uint64
}

func (a *arm64Machine) reg(name string) uint64 {
	v, ok := a.r[name]
	if !ok {
		panic("armsim: read of unset register " + name)
	}
	return v
}

func (a *arm64Machine) val(s string) uint64 {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "$") {
		t := s[1:]
		if v, err := strconv.ParseInt(t, 0, 64); err == nil {
			return uint64(v)
		}
		u, err := strconv.ParseUint(t, 0, 64)
		if err != nil {
			panic("armsim imm " + s)
		}
		return u
	}
	if i := strings.Index(s, "<<"); i >= 0 {
		k, _ := strconv.Atoi(s[i+2:])
		return a.reg(s[:i]) << uint(k)
	}
	if strings.Contains(s, "(") {
		v, ok := a.mem[s]
		if !ok {
			panic("armsim: read of unset memory " + s)
		}
		return v
	}
	return a.reg(s)
}

func (a *arm64Machine) cond(cc string) bool {
	switch cc {
	case "EQ":
		return a.z
	case "NE":
		return !a.z
	case "HS":
		return a.c
	case "LO":
		return !a.c
	case "MI":
		return a.n
	case "PL":
		return !a.n
	case "HI":
		return a.c && !a.z
	case "LS":
		return !a.c || a.z
	case "GE":
		return a.n == a.v
	case "LT":
		return a.n != a.v
	case "GT":
		return !a.z && a.n == a.v
	case "LE":
		return a.z || a.n != a.v
	}
	panic("armsim cond " + cc)
}

//nolint:gocognit,gocyclo // an interpreter's instruction switch; splitting it would only separate the cases.
func (a *arm64Machine) step(line string) {
	f := strings.Fields(line)
	op := f[0]
	var args []string
	if len(f) > 1 {
		for _, s := range strings.Split(strings.Join(f[1:], " "), ",") {
			args = append(args, strings.TrimSpace(s))
		}
	}
	set := func(dst string, v uint64) {
		if strings.Contains(dst, "(") {
			a.mem[dst] = v
			return
		}
		if !strings.HasPrefix(dst, "R") {
			panic("armsim dst " + dst)
		}
		a.r[dst] = v
	}
	w := false
	base := op
	switch op {
	case "MOVD":
		set(args[1], a.val(args[0]))
		return
	case "MOVWU":
		set(args[1], a.val(args[0])&0xffffffff)
		return
	case "MOVBU":
		set(args[1], a.val(args[0])&0xff)
		return
	case "RET", "NO_LOCAL_POINTERS":
		return
	case "CSET":
		v := uint64(0)
		if a.cond(args[0]) {
			v = 1
		}
		set(args[1], v)
		return
	case "CSEL":
		if a.cond(args[0]) {
			set(args[3], a.val(args[1]))
		} else {
			set(args[3], a.val(args[2]))
		}
		return
	case "UBFX":
		lsb, width := a.val(args[0]), a.val(args[2])
		set(args[3], a.val(args[1])>>lsb&(1<<width-1))
		return
	case "BFI":
		lsb, width := a.val(args[0]), a.val(args[2])
		mask := uint64(1<<width-1) << lsb
		set(args[3], a.reg(args[3])&^mask|a.val(args[1])<<lsb&mask)
		return
	case "MADD":
		set(args[3], a.val(args[1])+a.val(args[2])*a.val(args[0]))
		return
	case "NEG":
		set(args[1], -a.val(args[0]))
		return
	case "MVN":
		set(args[1], ^a.val(args[0]))
		return
	}
	if strings.HasSuffix(op, "W") {
		w = true
		base = strings.TrimSuffix(op, "W")
	}
	size := uint(64)
	if w {
		size = 32
	}
	m := func(v uint64) uint64 {
		if w {
			return v & 0xffffffff
		}
		return v
	}
	sign := func(v uint64) bool { return v>>(size-1)&1 == 1 }
	var x, y uint64 // y OP x
	dst := ""
	switch base {
	case "CMP", "CMN", "TST":
		x, y = m(a.val(args[0])), m(a.val(args[1]))
	default:
		x = m(a.val(args[0]))
		if len(args) == 3 {
			y, dst = m(a.val(args[1])), args[2]
		} else {
			y, dst = m(a.val(args[1])), args[1]
		}
	}
	var r uint64
	flags := 0
	switch base {
	case "ADD":
		r = y + x
	case "ADDS", "CMN":
		r, flags = y+x, 1
	case "SUB":
		r = y - x
	case "SUBS", "CMP":
		r, flags = y-x, 2
	case "AND":
		r = y & x
	case "ANDS", "TST":
		r, flags = y&x, 3
	case "ORR":
		r = y | x
	case "EOR":
		r = y ^ x
	case "MUL":
		r = y * x
	case "LSL":
		r = y << (x % uint64(size))
	case "LSR":
		r = y >> (x % uint64(size))
	case "ASR":
		if w {
			r = uint64(uint32(int32(uint32(y)) >> (x % 32)))
		} else {
			r = uint64(int64(y) >> (x % 64))
		}
	case "ROR":
		if w {
			r = uint64(bits.RotateLeft32(uint32(y), -int(x%32)))
		} else {
			r = bits.RotateLeft64(y, -int(x%64))
		}
	default:
		panic("armsim op " + op + " in: " + line)
	}
	r = m(r)
	switch flags {
	case 1:
		a.c = r < y
		a.v = sign(x) == sign(y) && sign(r) != sign(y)
	case 2:
		a.c = y >= x
		a.v = sign(x) != sign(y) && sign(r) != sign(y)
	case 3:
		a.c, a.v = false, false
	}
	if flags != 0 {
		a.z = r == 0
		a.n = sign(r)
	}
	if dst != "" {
		set(dst, r)
	}
}
