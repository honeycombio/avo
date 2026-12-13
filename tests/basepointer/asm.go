//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

func main() {
	TEXT("Restored", 0, "func(x uint64) uint64")
	Doc("Restored returns x + 1, and calls goBlock after using the base pointer register.")
	NoLocalPointers()
	frame := AllocLocal(8)
	MOVQ(reg.RBP, frame)
	MOVQ(Load(Param("x"), GP64()), reg.RBP)
	INCQ(reg.RBP)
	Store(reg.RBP, ReturnIndex(0))
	MOVQ(frame, reg.RBP)
	CALL(LabelRef("·goBlock(SB)"))
	RET()

	Generate()
}
