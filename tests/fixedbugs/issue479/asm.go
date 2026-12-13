//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
)

func main() {
	const n = 32 // more than there are registers

	TEXT("Gather", NOSPLIT, "func(table *[256]uint32, idx *[32][8]uint32, dst *[32][8]uint32)")
	Doc("Gather sets each dst[i][j] to table[idx[i][j]].")
	table := Load(Param("table"), GP64())
	idx := Load(Param("idx"), GP64())
	dst := Load(Param("dst"), GP64())
	for i := 0; i < n; i++ {
		index, mask, out := YMM(), YMM(), YMM()
		VMOVDQU(Mem{Base: idx, Disp: 32 * i}, index)
		VPCMPEQD(mask, mask, mask)
		// The three have to be different registers, although the index and mask
		// are not needed afterwards.
		VPGATHERDD(mask, Mem{Base: table, Index: index, Scale: 4}, out)
		VMOVDQU(out, Mem{Base: dst, Disp: 32 * i})
	}
	VZEROUPPER()
	RET()
	Generate()
}
