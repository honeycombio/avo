package issue193

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/cpu"
)

//go:generate go run asm.go -out issue193.s -stubs stub.go

func TestAddSubs(t *testing.T) {
	if !(cpu.X86.HasAVX2 && cpu.X86.HasAVX512F && cpu.X86.HasAVX512DQ && cpu.X86.HasAVX512VL) {
		t.Skipf("Skipping issue193 test because runtime lacks needed CPUID features")
	}

	in := [8]int64{7, 6, 5, 4, 3, 2, 1, 0}
	out := [8]int64{13, 1, 9, 1, 5, 1, 1, 1}

	val := in
	AddSubPairs(&val)
	if val != out {
		t.Errorf("Bad result %v", val)
	}

	val = in
	AddSubPairsNoBase(&val)
	if val != out {
		t.Errorf("Bad result %v", val)
	}
}

// table is a global, as its address must not change.
var table = [4]uint64{10, 20, 30, 40}

func TestGatherNoBase(t *testing.T) {
	if !cpu.X86.HasAVX2 {
		t.Skip("requires AVX2")
	}
	var addrs [4]uintptr
	for i := range addrs {
		addrs[i] = uintptr(unsafe.Pointer(&table[3-i]))
	}
	var got [4]uint64
	GatherNoBase(&addrs, &got)
	if want := [4]uint64{40, 30, 20, 10}; got != want {
		t.Errorf("got %v; want %v", got, want)
	}
}
