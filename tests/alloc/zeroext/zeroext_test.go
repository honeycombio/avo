package zeroext

import (
	"testing"

	"golang.org/x/sys/cpu"
)

//go:generate go run asm.go -out zeroext.s -stubs stub.go

func TestUpperHalves(t *testing.T) {
	if !cpu.X86.HasBMI1 || !cpu.X86.HasBMI2 || !cpu.X86.HasPOPCNT {
		t.Skip("requires BMI and POPCNT")
	}
	values := []uint64{0, 1, 5, 31, 32, 64, 0x7fffffff, 0x80000000, 0xffffffff, 1 << 63, 1<<64 - 1, 0xdeadbeefcafef00d}
	for _, x := range values {
		for _, count := range values {
			if got := UpperHalves(x, count); got != 0 {
				t.Errorf("UpperHalves(%#x, %#x) = %#x; expect 0", x, count, got)
			}
		}
	}
}

// TestMovesKept checks that a move that clears the upper half of a register remains
// if the instruction that follows depends on that half.
func TestMovesKept(t *testing.T) {
	for name, f := range map[string]func(x, src uint64) uint64{
		"MOVD":     MoveThenMOVD,
		"MOVQ":     MoveThenMOVQ,
		"BSFL":     MoveThenBSFL,
		"BSRL":     MoveThenBSRL,
		"CMPXCHGL": MoveThenCMPXCHGL,
		"native":   MoveThenNative,
	} {
		if got, want := f(0x1111111122222222, 0), uint64(0x22222222); got != want {
			t.Errorf("%s: got %#x; expect %#x", name, got, want)
		}
	}
}
