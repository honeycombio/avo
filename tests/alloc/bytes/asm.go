//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
	. "github.com/honeycombio/avo/reg"
)

func main() {
	TEXT("CRC", NOSPLIT, "func(p *[14]byte) uint32")
	Doc("CRC returns the CRC-32C of the bytes at p, each from another register, without the final inversion.")
	p := Load(Param("p"), R15)
	// The destination matters: with R8 or later, the encoding would be right.
	MOVL(I32(-1), EAX)
	bytes := []Register{CL, DL, BL, BPB, SIB, DIB, R8B, R9B, R10B, R11B, R12B, R13B, R14B}
	for i, r := range bytes {
		MOVB(Mem{Base: p, Disp: i}, r)
	}
	for _, r := range bytes {
		CRC32B(r, EAX)
	}
	CRC32B(Mem{Base: p, Disp: len(bytes)}, EAX)
	Store(EAX, ReturnIndex(0))
	RET()

	// Without care, the allocator would give x a register that has no high byte, and
	// others one that cannot be used along with it.
	TEXT("High", NOSPLIT, "func(x uint64, p *[8]uint64) (sum uint64)")
	Doc("High returns the sum of the words at p and twice the second byte of x, and stores the sum of the first two bytes of x to p.")
	q := Load(Param("p"), GP64())
	words := make([]GPVirtual, 8)
	for i := range words {
		words[i] = GP64()
		MOVQ(Mem{Base: q, Disp: 8 * i}, words[i])
	}
	x := Load(Param("x"), GP64()).(GPVirtual)
	z, b := GP64(), GP64()
	MOVBLZX(x.As8H(), z.As32())
	XORL(b.As32(), b.As32())
	MOVB(x.As8H(), b.As8())
	ADDB(x.As8(), x.As8H())
	MOVB(x.As8H(), Mem{Base: q})
	ADDQ(b, z)
	for _, w := range words {
		ADDQ(w, z)
	}
	Store(z, ReturnIndex(0))
	RET()
	Generate()
}
