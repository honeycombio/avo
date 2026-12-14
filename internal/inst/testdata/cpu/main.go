// Command cpu checks which registers instructions read and write. It is built
// by TestActionsOnCPU together with a function per instruction form.
package main

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"unsafe"
)

// state is the contents of the registers: AX, CX, DX, BX, SI, DI, R8 to R15, two
// words that are not used, K0 to K7, and Z0 to Z15. The generated assembly uses the
// same order. Without AVX-512, only the lower half of vector registers is used.
type state [152]uint64

// Indexes into the state.
const (
	r13    = 11
	opmask = 16
	vec    = 24
)

// bits is some bits of a word of the state.
type bits struct {
	word int
	mask uint64
}

// form is an instruction form, with the bits it is said to read and write.
type form struct {
	name    string
	run     func(in, out *state)
	mem     bool // has a memory operand, at (R13)
	in, out []bits
}

// used reports whether a word of the state is.
func used(i int) bool {
	switch {
	case i < opmask:
		return i < 14
	case i < vec:
		return avx512
	}
	return avx512 || i%8 < 4
}

func (s *state) randomize() {
	for i := range s {
		if used(i) {
			s[i] = rand.Uint64()
		}
	}
}

// name returns the name of a word of the state.
func name(i int) string {
	switch {
	case i < opmask:
		return []string{"AX", "CX", "DX", "BX", "SI", "DI", "R8", "R9", "R10", "R11", "R12", "R13", "R14", "R15"}[i]
	case i < vec:
		return fmt.Sprintf("K%d", i-opmask)
	}
	return fmt.Sprintf("Z%d[%d]", (i-vec)/8, i%8)
}

// check runs f twice, from states that differ in all that it is not said to
// read. The results must be the same, and the rest of the state unchanged.
func check(f *form, mem *[16]uint64) map[string]bool {
	errs := map[string]bool{}
	for trial := range 50 {
		var a, b, aout, bout state
		a.randomize()
		b.randomize()
		if f.mem {
			a[r13] = uint64(uintptr(unsafe.Pointer(mem)))
		}
		for _, in := range f.in {
			b[in.word] = a[in.word]&in.mask | b[in.word]&^in.mask
		}
		var out state
		for _, o := range f.out {
			out[o.word] = o.mask
		}

		var before [16]uint64
		for i := range before {
			before[i] = rand.Uint64()
		}
		if trial%2 == 0 {
			before[0] = a[0] // so that CMPXCHG exchanges
		}
		*mem = before
		f.run(&a, &aout)
		after := *mem
		*mem = before
		f.run(&b, &bout)
		if *mem != after {
			errs["memory depends on a register that is not an input"] = true
		}
		for i := range out {
			if (aout[i]^bout[i])&out[i] != 0 {
				errs[name(i)+" depends on a register that is not an input"] = true
			}
			if used(i) && (aout[i]^a[i])&^out[i] != 0 {
				errs[name(i)+" is not an output but changes"] = true
			}
		}
	}
	return errs
}

func main() {
	buf := make([]uint64, 32)
	for uintptr(unsafe.Pointer(&buf[0]))%64 != 0 {
		buf = buf[1:]
	}
	mem := (*[16]uint64)(unsafe.Pointer(&buf[0]))
	failed := false
	for i := range forms {
		for _, err := range slices.Sorted(maps.Keys(check(&forms[i], mem))) {
			fmt.Printf("%s: %s\n", forms[i].name, err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}
