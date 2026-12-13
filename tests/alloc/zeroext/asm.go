//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
	. "github.com/honeycombio/avo/reg"
)

type (
	unary  = func(Op)
	binary = func(_, _ Op)
	triple = func(_, _, _ Op)
)

func main() {
	TEXT("UpperHalves", NOSPLIT, "func(x, count uint64) uint64")
	Doc("UpperHalves runs instructions that clear the upper half of their destination,",
		"and returns the bits of it that any of them left.")
	x := Load(Param("x"), GP64())
	Load(Param("count"), RCX)
	bits := GP64()
	XORQ(bits, bits)

	// check runs an instruction that writes the register it is given.
	check := func(f func(dst GPVirtual)) {
		dst := GP64()
		MOVQ(I64(-1), dst)
		CMPQ(x, RCX) // for conditional moves, and instructions that use carry
		f(dst)
		SHRQ(U8(32), dst)
		ORQ(dst, bits)
	}

	for _, op := range []unary{INCL, DECL, NEGL, NOTL, BSWAPL} {
		check(func(dst GPVirtual) { op(dst.As32()) })
	}
	for _, op := range []binary{
		MOVL, ADDL, ADCL, SUBL, SBBL, ANDL, ORL, XORL, BLSRL, BLSIL, BLSMSKL, POPCNTL, LZCNTL, TZCNTL,
		CMOVLCC, CMOVLCS, CMOVLEQ, CMOVLGE, CMOVLGT, CMOVLHI, CMOVLLE, CMOVLLS, CMOVLLT, CMOVLMI,
		CMOVLNE, CMOVLOC, CMOVLOS, CMOVLPC, CMOVLPL, CMOVLPS,
	} {
		check(func(dst GPVirtual) { op(x.(GPVirtual).As32(), dst.As32()) })
	}
	check(func(dst GPVirtual) { MOVL(dst.As32(), dst.As32()) })
	check(func(dst GPVirtual) { LEAL(Mem{Base: x, Disp: 1}, dst.As32()) })

	b, w := x.(GPVirtual).As8(), x.(GPVirtual).As16()
	check(func(dst GPVirtual) { MOVBLZX(b, dst.As32()) })
	check(func(dst GPVirtual) { MOVBLSX(b, dst.As32()) })
	check(func(dst GPVirtual) { MOVWLZX(w, dst.As32()) })
	check(func(dst GPVirtual) { MOVWLSX(w, dst.As32()) })
	check(func(dst GPVirtual) { MOVBQZX(b, dst) })
	check(func(dst GPVirtual) { MOVWQZX(w, dst) })

	shll, shrl := func(n, dst Op) { SHLL(n, dst) }, func(n, dst Op) { SHRL(n, dst) }
	for _, op := range []binary{shll, shrl, SARL, ROLL, RORL} {
		check(func(dst GPVirtual) { op(CL, dst.As32()) })
		check(func(dst GPVirtual) { op(U8(5), dst.As32()) })
	}
	check(func(dst GPVirtual) { RORXL(U8(5), x.(GPVirtual).As32(), dst.As32()) })
	check(func(dst GPVirtual) { IMUL3L(U8(5), x.(GPVirtual).As32(), dst.As32()) })
	for _, op := range []triple{SHLXL, SHRXL, SARXL, BZHIL, BEXTRL, ANDNL} {
		check(func(dst GPVirtual) { op(ECX, x.(GPVirtual).As32(), dst.As32()) })
	}

	Store(bits, ReturnIndex(0))
	RET()
	Generate()
}
