// Command main runs programs and prints the first difference of each that does
// not leave the same in memory as its reference.
package main

import (
	"fmt"
	"math/rand"
	"unsafe"
)

// state is what programs load from and store to.
type state [512]uint64

type program struct {
	seed            int64
	reference, test func(*state)
}

// counters are the words that programs use to count iterations.
var counters = []int{120, 121}

// fill sets the state to random values, many of which are special.
func (st *state) fill(seed int64) {
	r := rand.New(rand.NewSource(seed))
	for i := range st {
		st[i] = r.Uint64()
		switch r.Intn(6) {
		case 0:
			st[i] = 0
		case 1:
			st[i] &^= 1<<32 - 1
		case 2:
			st[i] = 1<<64 - 1
		case 3:
			st[i] &= 0xff
		}
	}
}

// run returns what f makes of the state of a seed.
func run(f func(*state), st *state, seed int64) state {
	st.fill(seed)
	f(st)
	for _, c := range counters {
		st[c] = 0
	}
	return *st
}

func compare(p program, st *state) {
	for i := range int64(6) {
		seed := 31*p.seed + i
		want, got := run(p.reference, st, seed), run(p.test, st, seed)
		for w := range want {
			if got[w] != want[w] {
				fmt.Printf("%d word %d: got %#x, want %#x\n", p.seed, w, got[w], want[w])
				return
			}
		}
	}
}

func main() {
	// Some instructions need aligned memory.
	raw := make([]uint64, 512+8)
	offset := -uintptr(unsafe.Pointer(&raw[0])) % 64 / 8
	st := (*state)(raw[offset:])
	for _, p := range programs {
		compare(p, st)
	}
	fmt.Println("done")
}
