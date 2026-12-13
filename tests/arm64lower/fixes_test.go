package arm64lower

import (
	"math/bits"
	"testing"
	"unsafe"
)

// TestBitFieldCounts covers all counts of BZHIQ and BEXTRQ at run time. Those of
// 64 or more do not wrap, as they do for arm64 shifts.
func TestBitFieldCounts(t *testing.T) {
	shift := func(x uint64, n uint64) uint64 { return x >> n }
	low := func(x uint64, n uint64) uint64 {
		if n >= 64 {
			return x
		}
		return x & (1<<n - 1)
	}
	const rest = 0xabcd_0000_0000_0000 // the instructions ignore it
	for _, x := range []uint64{0, 1, 0x100000001, 0xdeadbeefcafef00d, 1 << 63, ^uint64(0)} {
		for n := range uint64(256) {
			if got, want := Bzhi(x, n|rest|0xff00), low(x, n); got != want {
				t.Errorf("Bzhi(%#x, %d) = %#x, want %#x", x, n, got, want)
			}
			for start := range uint64(256) {
				if got, want := Bextr(x, start|n<<8|rest), low(shift(x, start), n); got != want {
					t.Fatalf("Bextr(%#x, start %d, length %d) = %#x, want %#x", x, start, n, got, want)
				}
			}
		}
	}
}

func TestMovqX(t *testing.T) {
	const a, b, x = 0x0123456789abcdef, 0xfedcba9876543210, 0x5555666677778888
	p := [10]uint64{a, b}
	want := [10]uint64{a, a + 1, x, 0, a, 0, a, 0, a, 0}
	if MovqX(x, &p); p != want {
		t.Errorf("got  %#x\nwant %#x", p, want)
	}
	if got := MovqXByte(x); got != 0x77 {
		t.Errorf("MovqXByte(%#x) = %#x, want 0x77", uint64(x), got)
	}
}

func TestMovlX(t *testing.T) {
	const a, b, x = 0x0123456789abcdef, 0xfedcba9876543210, 0x5555666677778888
	p := [10]uint64{a, b, 0, 0, 0, 0, 0, 0, b, b}
	want := [10]uint64{a, a, x & 0xffffffff, 0, a & 0xffffffff, 0, x, 0, b>>32<<32 | a&0xffffffff, a & 0xffffffff}
	if MovlX(x, &p); p != want {
		t.Errorf("got  %#x\nwant %#x", p, want)
	}
}

func TestMovlThenMovd(t *testing.T) {
	if got, want := MovlThenMovd(0x1111111122222222), uint64(0x22222222); got != want {
		t.Errorf("got %#x, want %#x", got, want)
	}
}

func TestMulLWide(t *testing.T) {
	xs := []uint64{0, 1, 7, 0x7fffffff, 0x80000000, 0xffffffff, 0x123456789, ^uint64(0)}
	for _, x := range xs {
		for _, y := range xs {
			p := uint64(int64(int32(x)) * int64(int32(y)))
			if hi, lo := MulLWide(x, y); hi != p>>32 || lo != p&0xffffffff {
				t.Errorf("MulLWide(%#x, %#x) = %#x, %#x, want %#x, %#x", x, y, hi, lo, p>>32, p&0xffffffff)
			}
		}
	}
}

func TestNoFrameLocals(t *testing.T) {
	for _, x := range []uint64{0, 1, 1 << 62, ^uint64(0)} {
		if got, want := NoFrameLocals(x), bits.RotateLeft64(x, 1)&^1; got != want {
			t.Errorf("NoFrameLocals(%#x) = %#x, want %#x", x, got, want)
		}
	}
}

// TestContext calls Context as a closure with a value.
func TestContext(t *testing.T) {
	f := Context
	closure := &struct {
		code  uintptr
		value uint64
	}{**(**uintptr)(unsafe.Pointer(&f)), 42}
	f = *(*func() uint64)(unsafe.Pointer(&closure))
	if got := f(); got != 42 {
		t.Errorf("the closure has value %d, want 42", got)
	}
}
