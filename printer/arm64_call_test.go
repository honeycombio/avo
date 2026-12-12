package printer_test

import (
	"strings"
	"testing"

	"github.com/honeycombio/avo/attr"
	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
	"github.com/honeycombio/avo/reg"
)

func printCompiledARM64(t *testing.T, ctx *build.Context, cfg printer.Config) (string, error) {
	t.Helper()
	f, err := ctx.Result()
	if err != nil {
		t.Fatal(err)
	}
	if err := pass.Compile.Execute(f); err != nil {
		t.Fatal(err)
	}
	out, err := printer.NewARM64Asm(cfg).Print(f)
	return string(out), err
}

func TestARM64Call(t *testing.T) {
	const memmove = operand.LabelRef("runtime·memmove(SB)")
	t.Run("ArgumentsAndSlots", func(t *testing.T) {
		out, err := printCompiledARM64(t, foldContext(func(ctx *build.Context) {
			args, saved := ctx.AllocLocal(24), ctx.AllocLocal(8)
			a := ctx.GP64()
			ctx.MOVQ(operand.U32(1), a)
			ctx.MOVQ(a, args)
			ctx.MOVQ(a, saved)
			ctx.CALL(memmove)
			ctx.MOVQ(saved, a)
		}), printer.Config{ARM64PromoteStackSlots: true})
		if err != nil {
			t.Fatal(err)
		}
		// Promoting either would add as many moves as it removes.
		expectLines(t, out, []string{
			"MOVD R0, 8(RSP)", "MOVD R0, 32(RSP)", "CALL runtime·memmove(SB)", "MOVD 32(RSP), R0",
		}, []string{"R19"})
	})
	t.Run("PromotedOverCall", func(t *testing.T) {
		out, err := printCompiledARM64(t, foldContext(func(ctx *build.Context) {
			arg, n := ctx.AllocLocal(8), ctx.AllocLocal(8)
			ctx.MOVQ(operand.U32(1), arg)
			ctx.MOVQ(operand.U32(9), n)
			ctx.Label("loop")
			ctx.ADDQ(operand.U32(3), arg)
			ctx.DECQ(n)
			ctx.JNE(operand.LabelRef("loop"))
			ctx.CALL(memmove) // reads arg; n is not needed again
			ctx.ADDQ(operand.U32(5), arg)
			ctx.CALL(memmove)
		}), printer.Config{ARM64PromoteStackSlots: true})
		if err != nil {
			t.Fatal(err)
		}
		expectLines(t, out, []string{
			"ADD $0x00000003, R20, R20",
			"MOVD R20, 8(RSP)\n MOVD R19, 16(RSP)\n CALL runtime·memmove(SB)\n MOVD 8(RSP), R20\n ADD $0x00000005, R20, R20\n MOVD R20, 8(RSP)\n CALL runtime·memmove(SB)\n RET",
		}, nil)
	})
	t.Run("RenamedCallee", func(t *testing.T) {
		ctx := build.NewContext()
		for _, name := range []string{"callee_amd64", "caller"} {
			ctx.Function(name)
			ctx.SignatureExpr("func()")
			if name == "caller" {
				ctx.CALL(operand.LabelRef("·callee_amd64(SB)"))
				ctx.CALL(operand.LabelRef("·callee_amd64<ABI0>(SB)"))
				ctx.CALL(operand.LabelRef("·callee_amd64+0(SB)"))
				ctx.CALL(operand.LabelRef("·elsewhere_amd64(SB)"))
			}
			ctx.RET()
		}
		out, err := printCompiledARM64(t, ctx, printer.Config{})
		if err != nil {
			t.Fatal(err)
		}
		expectLines(t, out, []string{
			"TEXT ·callee_arm64(SB)", "CALL ·callee_arm64(SB)", "CALL ·callee_arm64<ABI0>(SB)", "CALL ·callee_arm64+0(SB)", "CALL ·elsewhere_amd64(SB)",
		}, nil)
	})

	for _, c := range []struct {
		name string
		body func(*build.Context)
		err  string
	}{
		{"LiveGP", func(ctx *build.Context) {
			ctx.MOVQ(operand.U32(1), reg.RBX)
			ctx.CALL(memmove)
			ctx.INCQ(reg.RBX)
		}, "BX would be overwritten"},
		{"LiveVirtualVector", func(ctx *build.Context) {
			x := ctx.XMM()
			ctx.PXOR(x, x)
			ctx.CALL(memmove)
			ctx.MOVOU(x, operand.Mem{Base: ctx.Load(ctx.Param("p"), ctx.GP64())})
		}, "X0 would be overwritten"},
		{"LiveAroundLoop", func(ctx *build.Context) {
			n := ctx.GP64()
			ctx.MOVQ(operand.U32(3), n)
			ctx.Label("loop")
			ctx.DECQ(n)
			ctx.JEQ(operand.LabelRef("done"))
			ctx.CALL(memmove)
			ctx.JMP(operand.LabelRef("loop"))
			ctx.Label("done")
		}, "would be overwritten"},
		{"RegisterResult", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("·f(SB)"))
			ctx.INCQ(reg.RAX)
		}, "AX would be overwritten"},
		{"RegisterArgument", func(ctx *build.Context) {
			ctx.MOVQ(ctx.Load(ctx.Param("p"), ctx.GP64()), reg.RAX)
			ctx.CALL(operand.LabelRef("·f(SB)"))
		}, "AX is loaded before the call but never read"},
		{"RegisterArgumentOnOnePath", func(ctx *build.Context) {
			ctx.XORL(reg.ESI, reg.ESI)
			ctx.CMPQ(reg.RAX, operand.U8(1))
			ctx.JEQ(operand.LabelRef("other"))
			ctx.CALL(memmove)
			ctx.JMP(operand.LabelRef("done"))
			ctx.Label("other")
			ctx.MOVQ(operand.U32(1), reg.RSI)
			ctx.Label("done")
		}, "SI is loaded before the call but never read"},
		{"VectorArgument", func(ctx *build.Context) {
			ctx.MOVOU(operand.Mem{Base: ctx.Load(ctx.Param("p"), ctx.GP64())}, reg.X3)
			ctx.CALL(memmove)
		}, "X3 is loaded before the call but never read"},
		{"LocalLabel", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("somewhere"))
		}, "must be a function symbol"},
		{"Offset", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("runtime·memmove+8(SB)"))
		}, "must be the start of a function"},
		{"OffsetInFile", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("·f<ABI0>-8(SB)"))
		}, "must be the start of a function"},
		{"ABIInternal", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("runtime·memmove<ABIInternal>(SB)"))
		}, "ABIInternal"},
		{"NoFrame", func(ctx *build.Context) {
			ctx.Attributes(attr.NOFRAME)
			ctx.CALL(memmove)
		}, "link register"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.SignatureExpr("func(p *byte)")
			c.body(ctx)
			ctx.RET()
			_, err := printCompiledARM64(t, ctx, printer.Config{})
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("error %v; want one containing %q", err, c.err)
			}
		})
	}
	// A callee in the same file is known to read a register, even if the caller
	// does too and so gives no sign of it.
	callWith := func(helper, caller func(*build.Context)) *build.Context {
		ctx := build.NewContext()
		ctx.Function("helper")
		ctx.SignatureExpr("func()")
		helper(ctx)
		ctx.RET()
		ctx.Function("f")
		ctx.SignatureExpr("func(x uint64)")
		caller(ctx)
		ctx.CALL(operand.LabelRef("·helper(SB)"))
		ctx.RET()
		return ctx
	}
	for _, c := range []struct {
		name   string
		helper func(*build.Context)
	}{
		{"CalleeReadsRegister", func(ctx *build.Context) {
			ctx.ADDQ(operand.U32(100), reg.RAX)
		}},
		// The allocator puts v in AX, which makes the only instruction that
		// names the argument a self-move, and that is pruned.
		{"CalleeCopiesRegister", func(ctx *build.Context) {
			v := ctx.GP64()
			ctx.MOVQ(reg.RAX, v)
			ctx.ADDQ(operand.U32(100), v)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := printCompiledARM64(t, callWith(c.helper, func(ctx *build.Context) {
				slot := ctx.AllocLocal(8)
				ctx.MOVQ(ctx.Load(ctx.Param("x"), ctx.GP64()), reg.RAX)
				ctx.MOVQ(reg.RAX, slot)
			}), printer.Config{ARM64PromoteStackSlots: true})
			if err == nil || !strings.Contains(err.Error(), "reads AX from its caller") {
				t.Fatalf("error %v; want one about AX", err)
			}
		})
	}
	// Unused results and undefined virtual registers are not arguments.
	t.Run("NotArguments", func(t *testing.T) {
		_, err := printCompiledARM64(t, callWith(func(ctx *build.Context) {
			ctx.INCQ(ctx.GP64())
		}, func(ctx *build.Context) {
			slot := ctx.AllocLocal(8)
			ctx.Load(ctx.Param("x"), reg.RAX)
			ctx.MULQ(reg.RAX) // DX is not used
			ctx.MOVQ(reg.RAX, slot)
		}), printer.Config{})
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("FlagsAcross", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("a branch read flags from before a call")
			}
		}()
		_, _ = printCompiledARM64(t, foldContext(func(ctx *build.Context) {
			ctx.CMPQ(reg.RAX, reg.RBX)
			ctx.CALL(memmove)
			ctx.JEQ(operand.LabelRef("end"))
			ctx.Label("end")
		}), printer.Config{})
	})
}

// TestARM64CallTwins checks calls to a generic function and its BMI2 twin, of
// which only one is emitted: calls to either go to that one, and it is the one
// whose registers matter.
func TestARM64CallTwins(t *testing.T) {
	for _, c := range []struct {
		name       string
		generic    string
		call       string
		preferBMI2 bool
		readsAX    string // the variant that takes an argument in AX
		want       string // the call emitted, or empty if refused
	}{
		{"SkippedBMI2", "h_amd64", "h_bmi2", false, "", "CALL ·h_arm64(SB)"},
		{"SkippedBMI2NoSuffix", "h", "h_bmi2", false, "", "CALL ·h(SB)"},
		{"EmittedNoSuffix", "h", "h", false, "", "CALL ·h(SB)"},
		{"SkippedGeneric", "h", "h", true, "", "CALL ·h_arm64(SB)"},
		{"EmittedReadsRegister", "h_amd64", "h_bmi2", false, "h_amd64", ""},
		{"SkippedReadsRegister", "h_amd64", "h_bmi2", false, "h_bmi2", "CALL ·h_arm64(SB)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := build.NewContext()
			for _, name := range []string{c.generic, "h_bmi2"} {
				ctx.Function(name)
				ctx.SignatureExpr("func()")
				if name == c.readsAX {
					ctx.INCQ(reg.RAX)
				}
				ctx.RET()
			}
			ctx.Function("caller")
			ctx.SignatureExpr("func()")
			ctx.CALL(operand.LabelRef("·" + c.call + "(SB)"))
			ctx.RET()
			out, err := printCompiledARM64(t, ctx, printer.Config{ARM64PreferBMI2: c.preferBMI2})
			if c.want == "" {
				if err == nil || !strings.Contains(err.Error(), "reads AX from its caller") {
					t.Fatalf("error %v; want one about AX", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			expectLines(t, out, []string{c.want}, nil)
		})
	}
}
