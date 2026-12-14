//go:build ignore

package main

import (
	. "github.com/honeycombio/avo/build"
	. "github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

func main() {
	TEXT("CallGo", 0, "func(x uint64, how int) uint64")
	Doc("CallGo returns x + goAdd(x, how).")
	NoLocalPointers()
	args, saved := AllocLocal(24), AllocLocal(8)
	x := Load(Param("x"), GP64())
	MOVQ(x, saved)
	MOVQ(x, args.Offset(0))
	MOVQ(Load(Param("how"), GP64()), args.Offset(8))
	CALL(LabelRef("·goAdd(SB)"))
	sum := GP64()
	MOVQ(args.Offset(16), sum)
	ADDQ(saved, sum)
	Store(sum, ReturnIndex(0))
	RET()

	TEXT("CallGoPointer", 0, "func(p *uint64, how int)")
	Doc("CallGoPointer calls goIncrement(p, how), and then adds 100 to *p.")
	Pragma("noescape") // so that p can point to the stack
	NoLocalPointers()
	args = AllocLocal(16)
	MOVQ(Load(Param("p"), GP64()), args.Offset(0))
	MOVQ(Load(Param("how"), GP64()), args.Offset(8))
	CALL(LabelRef("·goIncrement(SB)"))
	p := Load(Param("p"), GP64()) // again, as the stack may have moved
	ADDQ(U8(100), Mem{Base: p})
	RET()

	TEXT("CallGoNoLocals", 0, "func()")
	Doc("CallGoNoLocals calls goCollect. avo adds a local to save the base pointer.")
	CALL(LabelRef("·goCollect(SB)"))
	XORQ(reg.RBP, reg.RBP)
	RET()

	TEXT("CallInternal", NOSPLIT, "func(x uint64) uint64")
	Doc("CallInternal returns 3x + 1, with the help of an internal function.")
	result := AllocLocal(8)
	Load(Param("x"), reg.RAX)
	LEAQ(result, reg.RDI)
	CALL(LabelRef("triple<>(SB)"))
	MOVQ(result, reg.RAX)
	INCQ(reg.RAX)
	Store(reg.RAX, ReturnIndex(0))
	RET()

	TEXT("AddOrTail", 0, "func(x uint64, how int) uint64")
	Doc("AddOrTail returns goAdd(2x, how), or 7 if x is zero. It has locals and overwrites the base pointer before it jumps to goAdd.")
	local := AllocLocal(64)
	x = Load(Param("x"), GP64())
	TESTQ(x, x)
	JNE(LabelRef("tail"))
	MOVQ(U32(7), x)
	Store(x, ReturnIndex(0))
	RET()
	Label("tail")
	ADDQ(x, x)
	MOVQ(x, local)
	MOVQ(local, reg.RBP)
	MOVQ(reg.RBP, NewParamAddr("x", 0)) // the argument of goAdd
	JMP(LabelRef("·goAdd(SB)"))

	TEXT("TailInternal", NOSPLIT, "func(p *uint64, x uint64)")
	Doc("TailInternal sets *p to 5x. It jumps to an internal function that does so.")
	Load(Param("x"), reg.RAX)
	LEAQ(Mem{Base: reg.RAX, Index: reg.RAX, Scale: 4}, reg.RAX)
	Load(Param("p"), reg.RDI)
	JMP(LabelRef("storeResult<>(SB)"))

	TEXT("AddNext", 0, "func(x *[13]uint64, clear bool)")
	Doc("AddNext adds to each of x the next, and to the last the first. If clear is set, it sets the first to zero before. It calls goCollect in between.",
		"It needs all registers but BP and SP, including those that it sets on one path only.")
	NoLocalPointers()
	NoRegisterArguments()
	sums := AllocLocal(13 * 8)
	clear := Load(Param("clear"), GP8())
	TESTB(clear, clear)
	JEQ(LabelRef("add"))
	Load(Param("x"), reg.RDI)
	XORL(reg.ESI, reg.ESI)
	MOVQ(reg.RSI, Mem{Base: reg.RDI})
	Label("add")
	p = Load(Param("x"), GP64())
	var v [13]Op
	for i := range v {
		r := GP64()
		MOVQ(Mem{Base: p, Disp: 8 * i}, r)
		v[i] = r
	}
	first := GP64()
	MOVQ(v[0], first)
	for i := range v {
		if i+1 < len(v) {
			ADDQ(v[i+1], v[i])
		} else {
			ADDQ(first, v[i])
		}
		MOVQ(v[i], sums.Offset(8*i))
	}
	CALL(LabelRef("·goCollect(SB)"))
	p = Load(Param("x"), GP64())
	for i := range v {
		sum := GP64()
		MOVQ(sums.Offset(8*i), sum)
		MOVQ(sum, Mem{Base: p, Disp: 8 * i})
	}
	RET()

	InternalFunction("storeResult")
	Attributes(NOSPLIT)
	Doc("storeResult stores AX at (DI).")
	MOVQ(reg.RAX, Mem{Base: reg.RDI})
	RET()

	InternalFunction("triple")
	Attributes(NOSPLIT)
	Doc("triple stores 3 * AX at (DI).")
	LEAQ(Mem{Base: reg.RAX, Index: reg.RAX, Scale: 2}, reg.RAX)
	MOVQ(reg.RAX, Mem{Base: reg.RDI})
	RET()

	Generate()
}
