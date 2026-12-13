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
