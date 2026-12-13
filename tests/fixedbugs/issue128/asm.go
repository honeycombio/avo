//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

func main() {
	generate("Upper", func(src Mem, dst reg.VecVirtual) { VMOVDQU(src, dst.AsX()) })
	generate("UpperNative", func(src Mem, dst reg.VecVirtual) {
		AMD64("VMOVDQU (%0), %1", []Op{src.Base}, []Op{dst.AsX()})
	})
	Generate()
}

// generate builds a function that copies b to c while only the upper half of
// another register is in use.
func generate(name string, load func(src Mem, dst reg.VecVirtual)) {
	TEXT(name, NOSPLIT, "func(a *[32]byte, b, c *[16]byte)")
	Doc(name + " sets c to b, and the lower half of a to b.")
	a := Mem{Base: Load(Param("a"), GP64())}
	b := Mem{Base: Load(Param("b"), GP64())}
	c := Mem{Base: Load(Param("c"), GP64())}

	x, y := YMM(), YMM()
	VMOVDQU(a, x)
	load(b, y) // clears the upper half of its register
	VMOVDQU(y.AsX(), c)
	MOVOU(b, x.AsX()) // keeps the upper half of x
	VMOVDQU(x, a)
	VZEROUPPER()
	RET()
}
