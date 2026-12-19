package printer_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
	"github.com/honeycombio/avo/reg"
)

// foldContext builds a single function from body, for the copy-fold tests.
func foldContext(body func(ctx *build.Context)) *build.Context {
	ctx := build.NewContext()
	ctx.Function("f")
	ctx.SignatureExpr("func()")
	body(ctx)
	ctx.RET()
	return ctx
}

// expectLines checks for the presence and absence of instructions in out.
// Operands are column-aligned per block, so runs of spaces are collapsed on
// both sides before comparing.
func expectLines(t *testing.T, out string, want []string, reject []string) {
	t.Helper()
	norm := regexp.MustCompile(`[ \t]+`)
	flat := norm.ReplaceAllString(out, " ")
	for _, w := range want {
		if !strings.Contains(flat, norm.ReplaceAllString(w, " ")) {
			t.Errorf("expected %q in:\n%s", w, out)
		}
	}
	for _, r := range reject {
		if strings.Contains(flat, norm.ReplaceAllString(r, " ")) {
			t.Errorf("did not expect %q in:\n%s", r, out)
		}
	}
}

// TestARM64ShiftCountFold covers the count fold (see shiftFolds): the copy
// into CL is dropped and the shift reads the original register, but only
// when RCX is provably dead after the shift and the source is unchanged.
func TestARM64ShiftCountFold(t *testing.T) {
	t.Run("Folded", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVQ(operand.U32(0), reg.RCX) // fresh definition: the copy is dead
		}), printer.NewARM64Asm)
		// Both folds apply: count from R7 (x86 R8), source from R8 (x86 R9).
		expectLines(t, out, []string{"LSL R7, R8, R3"}, []string{"MOVD R7, R1", "MOVD R8, R3"})
	})
	t.Run("FoldedROL", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.ROLQ(reg.CL, reg.RBX)
			ctx.MOVQ(operand.U32(0), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"NEG R7, R16", "ROR R16, R3, R3"}, []string{"MOVD R7, R1"})
	})
	t.Run("Folded32", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHRL(reg.CL, reg.EBX)
			ctx.XORQ(reg.RCX, reg.RCX) // a cancelling XOR is a pure definition
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"LSRW R7, R3, R3"}, []string{"MOVD R7, R1"})
	})
	t.Run("Folded32BitRedefinition", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVL(operand.U32(1), reg.ECX) // zero-extends: all of RCX replaced
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"LSL R7, R3, R3"}, []string{"MOVD R7, R1"})
	})
	// A narrower write keeps the rest of RCX, so the copy is still observable.
	for _, c := range []struct {
		name  string
		write func(ctx *build.Context)
	}{
		{"RefusedByteRedefinition", func(ctx *build.Context) { ctx.MOVB(operand.U8(1), reg.CL) }},
		{"RefusedWordRedefinition", func(ctx *build.Context) { ctx.MOVW(operand.U16(1), reg.CX) }},
		{"RefusedSetccRedefinition", func(ctx *build.Context) {
			ctx.TESTQ(reg.RBX, reg.RBX)
			ctx.SETPL(reg.CL)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := Print(t, foldContext(func(ctx *build.Context) {
				ctx.MOVQ(reg.R8, reg.RCX)
				ctx.SHLQ(reg.CL, reg.RBX)
				c.write(ctx)
			}), printer.NewARM64Asm)
			expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
		})
	}
	t.Run("RefusedLabelBeforeRedefinition", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.Label("join")
			ctx.MOVQ(operand.U32(0), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedReadAfterShift", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVQ(reg.RCX, reg.RDX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedReadModifyWriteAfterShift", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.ADDQ(operand.U32(1), reg.RCX) // writes RCX, but reads it too
			ctx.MOVQ(reg.RCX, reg.RDX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedSourceWrittenBeforeShift", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.ADDQ(operand.U32(1), reg.R8)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVQ(operand.U32(0), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedSourceByteWrittenBeforeShift", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.MOVB(operand.U8(1), reg.R8B) // a partial write is still a write
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVQ(operand.U32(0), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedShiftOfRCX", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RCX)
			ctx.MOVQ(operand.U32(0), reg.RDX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R1, R1"}, nil)
	})
	t.Run("RefusedBranchBeforeRedefinition", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.JMP(operand.LabelRef("next"))
			ctx.Label("next")
			ctx.MOVQ(operand.U32(0), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedMemoryOperandReadsRCX", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, reg.RCX) // reads RCX as an address
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
	t.Run("RefusedNoRedefinitionBeforeReturn", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R8, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R7, R1", "LSL R1, R3, R3"}, nil)
	})
}

// TestARM64ShiftSourceFold covers the source fold (see shiftFolds): a copy
// whose only reader is a shift that overwrites it becomes the shift's source.
func TestARM64ShiftSourceFold(t *testing.T) {
	t.Run("Folded", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SHRQ(operand.U8(3), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"LSR $0x03, R8, R3"}, []string{"MOVD R8, R3"})
	})
	t.Run("FoldedROLImmediate", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ROLQ(operand.U8(5), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"ROR $59, R8, R3"}, []string{"MOVD R8, R3"})
	})
	t.Run("FoldedAcrossNeutralInstruction", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.U32(1), reg.RDX)
			ctx.SHRQ(operand.U8(3), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"LSR $0x03, R8, R3"}, []string{"MOVD R8, R3"})
	})
	t.Run("FoldedIntoRCXWithImmediateCount", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RCX)
			ctx.SHLQ(operand.U8(2), reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"LSL $0x02, R8, R1"}, []string{"MOVD R8, R1"})
	})
	t.Run("RefusedDestinationReadBetween", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(reg.RBX, reg.RDX)
			ctx.SHRQ(operand.U8(3), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R8, R3", "LSR $0x03, R3, R3"}, nil)
	})
	t.Run("RefusedSourceWrittenBetween", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.U32(1), reg.R9)
			ctx.SHRQ(operand.U8(3), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R8, R3", "LSR $0x03, R3, R3"}, nil)
	})
	t.Run("RefusedLabelBetween", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.Label("join")
			ctx.SHRQ(operand.U8(3), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R8, R3", "LSR $0x03, R3, R3"}, nil)
	})
	t.Run("RefusedCountAliasesCopy", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RCX)
			ctx.SHLQ(reg.CL, reg.RCX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R8, R1", "LSL R1, R1, R1"}, nil)
	})
	t.Run("RefusedDoubleShift", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("expected the three-operand shift to be rejected")
			}
		}()
		Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SHLQ(operand.U8(8), reg.RDX, reg.RBX)
		}), printer.NewARM64Asm)
	})
}

// TestARM64ArithSourceFold covers the source fold for arithmetic (see
// shiftFolds): "MOVQ a, d; SUBQ b, d" is a single three-operand SUB, but only
// when nothing could observe the copy.
func TestARM64ArithSourceFold(t *testing.T) {
	for _, c := range []struct {
		name string
		body func(ctx *build.Context)
		want []string
	}{
		{"SUBQ", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.SUBQ(reg.RDX, reg.RBX) }, []string{"SUB R2, R8, R3"}},
		{"ADDQ", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.ADDQ(reg.RDX, reg.RBX) }, []string{"ADD R2, R8, R3"}},
		{"ANDQ", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.ANDQ(reg.RDX, reg.RBX) }, []string{"AND R2, R8, R3"}},
		{"ORQ", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.ORQ(reg.RDX, reg.RBX) }, []string{"ORR R2, R8, R3"}},
		{"XORQ", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.XORQ(reg.RDX, reg.RBX) }, []string{"EOR R2, R8, R3"}},
		{"SUBL", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.SUBL(reg.EDX, reg.EBX) }, []string{"SUBW R2, R8, R3"}},
		{"ORL", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.ORL(reg.EDX, reg.EBX) }, []string{"ORRW R2, R8, R3"}},
		{"Immediate", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.SUBQ(operand.U32(5), reg.RBX) }, []string{"SUB $0x00000005, R8, R3"}},
		{"SourceIsCopiedRegister", func(ctx *build.Context) { ctx.MOVQ(reg.R9, reg.RBX); ctx.SUBQ(reg.R9, reg.RBX) }, []string{"SUB R8, R8, R3"}},
		{"FlagsSet", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SUBQ(reg.RDX, reg.RBX)
			ctx.JZ(operand.LabelRef("out"))
			ctx.Label("out")
		}, []string{"SUBS R2, R8, R3"}},
		{"AcrossNeutralInstruction", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.U32(1), reg.RSI)
			ctx.SUBQ(reg.RDX, reg.RBX)
		}, []string{"SUB R2, R8, R3"}},
	} {
		t.Run("Folded"+c.name, func(t *testing.T) {
			out := Print(t, foldContext(c.body), printer.NewARM64Asm)
			expectLines(t, out, c.want, []string{"MOVD R8, R3"})
		})
	}
	for _, c := range []struct {
		name string
		body func(ctx *build.Context)
		want []string
	}{
		{"DestinationReadBetween", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(reg.RBX, reg.RSI)
			ctx.SUBQ(reg.RDX, reg.RBX)
		}, []string{"MOVD R8, R3", "SUB R2, R3, R3"}},
		{"SourceWrittenBetween", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.U32(1), reg.R9)
			ctx.SUBQ(reg.RDX, reg.RBX)
		}, []string{"MOVD R8, R3", "SUB R2, R3, R3"}},
		{"SourceIsDestination", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SUBQ(reg.RBX, reg.RBX)
		}, []string{"MOVD R8, R3"}},
		{"MemoryBasedOnDestination", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.Mem{Base: reg.RBX, Disp: 8}, reg.RBX)
		}, []string{"MOVD R8, R3"}},
		{"MemoryIndexedByDestination", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.ADDQ(operand.Mem{Base: reg.RSI, Index: reg.RBX, Scale: 8}, reg.RBX)
		}, []string{"MOVD R8, R3"}},
		{"LabelBetween", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.Label("join")
			ctx.SUBQ(reg.RDX, reg.RBX)
		}, []string{"MOVD R8, R3", "SUB R2, R3, R3"}},
		{"BranchBetween", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.JMP(operand.LabelRef("out"))
			ctx.Label("out")
			ctx.SUBQ(reg.RDX, reg.RBX)
		}, []string{"MOVD R8, R3"}},
		{"MemoryDestination", func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.SUBQ(reg.RDX, operand.Mem{Base: reg.RSI})
		}, []string{"MOVD R8, R3"}},
	} {
		t.Run("Refused"+c.name, func(t *testing.T) {
			out := Print(t, foldContext(c.body), printer.NewARM64Asm)
			expectLines(t, out, c.want, nil)
		})
	}
	// A pair maddFolds fuses owns its ADDQ: "MOVQ a, y" must stay a copy.
	t.Run("RefusedMADDAdd", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(reg.R9, reg.RBX)
			ctx.IMULQ(reg.RDX, reg.RSI)
			ctx.ADDQ(reg.RSI, reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD R8, R3", "MADD"}, nil)
	})
}

// TestARM64ArithSourceFoldCoalescing covers the arithmetic source fold with
// stack-slot promotion (see acceptArith): a fold is applied only where the
// coalescing plan leaves its nodes alone, so the output is never worse than
// without the fold.
func TestARM64ArithSourceFoldCoalescing(t *testing.T) {
	cfg := printer.NewGoRunConfig()
	cfg.ARM64PromoteStackSlots = true
	t.Run("RefusedWhereCoalescingRemovesTheCopy", func(t *testing.T) {
		// Load a slot, copy it, add and store back: coalescing renames all
		// of it to the slot's register, which needs no move.
		ctx := build.NewContext()
		ctx.Function("f")
		s := ctx.AllocLocal(8)
		ctx.Label("loop")
		ctx.MOVQ(s, reg.RAX)
		ctx.MOVQ(reg.RAX, reg.RDX)
		ctx.ADDQ(reg.RBX, reg.RDX)
		ctx.MOVQ(reg.RDX, s)
		ctx.DECQ(reg.RBX)
		ctx.JNE(operand.LabelRef("loop"))
		ctx.RET()
		out, err := printCompiledARM64(t, ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		expectLines(t, out, []string{"ADD R3, R19, R19"}, []string{"MOVD R19, R0", "MOVD R2, R19"})
	})
	t.Run("FoldedWhereOnlyTheDestinationIsCoalesced", func(t *testing.T) {
		// The destination is stored to a slot, and coalescing gives it the slot's
		// register. The fold writes it there, without the copy.
		ctx := build.NewContext()
		ctx.Function("f")
		s := ctx.AllocLocal(8)
		ctx.MOVQ(reg.R9, reg.RBX)
		ctx.SUBQ(reg.RDX, reg.RBX)
		ctx.MOVQ(reg.RBX, s)
		ctx.MOVQ(s, reg.RSI)
		ctx.ADDQ(reg.RSI, reg.RDX)
		ctx.RET()
		out, err := printCompiledARM64(t, ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		expectLines(t, out, []string{"SUB R2, R8, R19"}, []string{"MOVD R8, R19"})
	})
	t.Run("FoldedWhereNothingIsRenamed", func(t *testing.T) {
		// A promoted slot is in use elsewhere, but the copy is of plain registers.
		ctx := build.NewContext()
		ctx.Function("f")
		s := ctx.AllocLocal(8)
		ctx.MOVQ(reg.R9, s)
		ctx.MOVQ(reg.R9, reg.RBX)
		ctx.SUBQ(reg.RDX, reg.RBX)
		ctx.MOVQ(s, reg.RSI)
		ctx.RET()
		out, err := printCompiledARM64(t, ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		expectLines(t, out, []string{"SUB R2, R8, R3"}, []string{"MOVD R8, R3"})
	})
}

// TestARM64SetccZeroFold covers setccFolds: a SETcc into a register that was
// zeroed and not touched since writes the whole register with CSET.
func TestARM64SetccZeroFold(t *testing.T) {
	t.Run("FoldedXORL", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.XORL(reg.EAX, reg.EAX)
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETGE(reg.AL)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"CSET GE, R0"}, []string{"MOVD $0, R0", "BFI"})
	})
	t.Run("FoldedMOVQZero", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.MOVQ(operand.U32(0), reg.RAX)
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETEQ(reg.AL)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"CSET EQ, R0"}, []string{"MOVD $0x00000000, R0", "MOVD $0, R0", "BFI"})
	})
	t.Run("RefusedRegisterReadBetween", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.XORQ(reg.RAX, reg.RAX)
			ctx.ADDQ(reg.RAX, reg.RBX)
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETGE(reg.AL)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD $0, R0", "CSET GE, R16", "BFI $0, R16, $8, R0"}, nil)
	})
	t.Run("RefusedZeroingFlagsConsumed", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.XORQ(reg.RAX, reg.RAX)
			ctx.SETEQ(reg.BL) // reads the XOR's ZF
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETGE(reg.AL)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD $0, R0", "TST R0, R0", "BFI $0, R16, $8, R0"}, nil)
	})
	t.Run("RefusedLabelBetween", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.XORQ(reg.RAX, reg.RAX)
			ctx.Label("join")
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETGE(reg.AL)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"MOVD $0, R0", "BFI $0, R16, $8, R0"}, nil)
	})
	t.Run("RefusedHighByte", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("expected SETcc into a high byte to be rejected")
			}
		}()
		Print(t, foldContext(func(ctx *build.Context) {
			ctx.XORQ(reg.RAX, reg.RAX)
			ctx.CMPQ(reg.RBX, reg.RDX)
			ctx.SETGE(reg.AH)
		}), printer.NewARM64Asm)
	})
}

// TestARM64ADCQ covers the full-width carry accumulate.
func TestARM64ADCQ(t *testing.T) {
	t.Run("Lowered", func(t *testing.T) {
		out := Print(t, foldContext(func(ctx *build.Context) {
			ctx.CMPQ(reg.RAX, operand.U8(4))
			ctx.ADCQ(operand.I8(0), reg.RBX)
		}), printer.NewARM64Asm)
		expectLines(t, out, []string{"CSINC HS, R3, R3, R3"}, []string{"BFI"})
	})
	t.Run("NonZeroImmediateRejected", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("expected ADCQ with a non-zero immediate to be rejected")
			}
		}()
		Print(t, foldContext(func(ctx *build.Context) {
			ctx.CMPQ(reg.RAX, operand.U8(4))
			ctx.ADCQ(operand.I8(1), reg.RBX)
		}), printer.NewARM64Asm)
	})
}

// TestARM64MADDFold covers maddFolds: an adjacent "IMULQ a, t; ADDQ x, y" pair
// becomes one MADD when the add accumulates into the product, or adds the
// product into another register that t is provably dead after -- including
// across a loop's back edge -- and is left alone otherwise.
func TestARM64MADDFold(t *testing.T) {
	cases := []struct {
		name   string
		body   func(ctx *build.Context)
		want   []string
		reject []string
	}{
		{
			name: "AccumulateIntoProduct",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RCX, reg.RAX) // RAX = RAX*RBX + RCX
				ctx.ADDQ(reg.RAX, reg.RDX) // RAX stays live: this form needs no proof
			},
			want:   []string{"MADD R3, R1, R0, R0"},
			reject: []string{"MUL R3, R0, R0"},
		},
		{
			name: "AddProductDeadAfter",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX) // RCX += RAX*RBX
				ctx.MOVQ(operand.U32(0), reg.RAX)
			},
			want:   []string{"MADD R3, R1, R0, R1"},
			reject: []string{"MUL R3, R0, R0"},
		},
		{
			name: "AddProductDeadAtReturn",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX)
			},
			want:   []string{"MADD R3, R1, R0, R1"},
			reject: []string{"MUL R3, R0, R0"},
		},
		{
			name: "AddProductLiveAfter",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX)
				ctx.ADDQ(reg.RAX, reg.RDX) // reads the product MADD would never write
			},
			want:   []string{"MUL R3, R0, R0", "ADD R0, R1, R1"},
			reject: []string{"MADD"},
		},
		{
			name: "ReuseProductRegister",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX) // only this product is dead
				ctx.IMULQ(reg.RBX, reg.RDX)
				ctx.ADDQ(reg.RDX, reg.RCX)
				ctx.MOVQ(reg.RDX, reg.RAX)
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RDX)
				ctx.ADDQ(reg.RAX, reg.RCX)
			},
			want:   []string{"MADD R3, R1, R0, R1", "MUL R3, R2, R2", "MUL R3, R0, R0"},
			reject: []string{"MADD R3, R1, R2, R1", "MADD R3, R2, R0, R2"},
		},
		{
			name: "AddProductLiveThroughPartialRedefinition",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX)
				ctx.MOVW(operand.U16(1), reg.AX) // keeps bits 16-63 of the product
				ctx.ADDQ(reg.RAX, reg.RDX)
			},
			want:   []string{"MUL R3, R0, R0"},
			reject: []string{"MADD"},
		},
		{
			name: "AddProductLiveAcrossBackEdge",
			body: func(ctx *build.Context) {
				ctx.Label("loop")
				ctx.ADDQ(reg.RAX, reg.RDX) // the previous iteration's product
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX)
				ctx.DECQ(reg.RSI)
				ctx.JNZ(operand.LabelRef("loop"))
			},
			want:   []string{"MUL R3, R0, R0"},
			reject: []string{"MADD"},
		},
		{
			name: "AddProductDeadAcrossBackEdge",
			body: func(ctx *build.Context) {
				ctx.Label("loop")
				ctx.MOVQ(reg.RDI, reg.RAX) // redefined before any read
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RCX)
				ctx.DECQ(reg.RSI)
				ctx.JNZ(operand.LabelRef("loop"))
			},
			want:   []string{"MADD R3, R1, R0, R1"},
			reject: []string{"MUL R3, R0, R0"},
		},
		{
			name: "FlagsConsumed",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RCX, reg.RAX)
				ctx.JZ(operand.LabelRef("done")) // reads the ADDQ's flags
				ctx.MOVQ(operand.U32(1), reg.RDX)
				ctx.Label("done")
			},
			want:   []string{"MUL R3, R0, R0"},
			reject: []string{"MADD"},
		},
		{
			name: "NotAdjacent",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.MOVQ(reg.RDX, reg.RSI)
				ctx.ADDQ(reg.RCX, reg.RAX)
			},
			want:   []string{"MUL R3, R0, R0"},
			reject: []string{"MADD"},
		},
		{
			name: "Doubling",
			body: func(ctx *build.Context) {
				ctx.IMULQ(reg.RBX, reg.RAX)
				ctx.ADDQ(reg.RAX, reg.RAX)
			},
			want:   []string{"MUL R3, R0, R0", "ADD R0, R0, R0"},
			reject: []string{"MADD"},
		},
		{
			name: "ThirtyTwoBit",
			body: func(ctx *build.Context) {
				ctx.IMULL(reg.EBX, reg.EAX)
				ctx.ADDL(reg.ECX, reg.EAX)
			},
			reject: []string{"MADD"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := Print(t, foldContext(c.body), printer.NewARM64Asm)
			expectLines(t, out, c.want, c.reject)
		})
	}
}

// TestARM64VecPairFold covers vecPairFold: adjacent 16-byte loads or stores at
// d and d+16 off one base become one FLDPQ or FSTPQ, and nothing else does.
func TestARM64VecPairFold(t *testing.T) {
	m := func(base reg.Register, disp int) operand.Mem { return operand.Mem{Base: base, Disp: disp} }
	cases := []struct {
		name   string
		body   func(ctx *build.Context)
		want   []string
		reject []string
	}{
		{
			name: "Load",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 16), reg.X1)
			},
			want:   []string{"FLDPQ (R5), (F0, F1)"},
			reject: []string{"FMOVQ"},
		},
		{
			name: "Store",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(reg.X2, m(reg.RDI, 32))
				ctx.MOVUPS(reg.X3, m(reg.RDI, 48))
			},
			want:   []string{"FSTPQ (F2, F3), 32(R6)"},
			reject: []string{"FMOVQ"},
		},
		{
			name: "LoadsThenStores",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 16), reg.X1)
				ctx.MOVUPS(reg.X0, m(reg.RDI, 0))
				ctx.MOVUPS(reg.X1, m(reg.RDI, 16))
			},
			want:   []string{"FLDPQ (R5), (F0, F1)", "FSTPQ (F0, F1), (R6)"},
			reject: []string{"FMOVQ"},
		},
		{
			name: "MaxOffset",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 1008), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 1024), reg.X1)
			},
			want: []string{"FLDPQ 1008(R5), (F0, F1)"},
		},
		{
			name: "RefusedOutOfRange",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 1024), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 1040), reg.X1)
			},
			want:   []string{"FMOVQ 1024(R5), F0", "FMOVQ 1040(R5), F1"},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedSameLoadDst",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 16), reg.X0)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedDifferentBase",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RDI, 16), reg.X1)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedGap",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 32), reg.X1)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedReversed",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 16), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 0), reg.X1)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedMisaligned",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 8), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 24), reg.X1)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "RefusedLoadAndStore",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(reg.X1, m(reg.RSI, 16))
			},
			reject: []string{"FLDPQ", "FSTPQ"},
		},
		{
			name: "RefusedLabelBetween",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(reg.X0, m(reg.RDI, 0))
				ctx.Label("join")
				ctx.MOVUPS(reg.X1, m(reg.RDI, 16))
			},
			reject: []string{"FSTPQ"},
		},
		{
			name: "RefusedIndexed",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(operand.Mem{Base: reg.RSI, Index: reg.RCX, Scale: 1}, reg.X0)
				ctx.MOVUPS(operand.Mem{Base: reg.RSI, Index: reg.RCX, Scale: 1, Disp: 16}, reg.X1)
			},
			reject: []string{"FLDPQ"},
		},
		{
			name: "ThreeMovesPairOnce",
			body: func(ctx *build.Context) {
				ctx.MOVUPS(m(reg.RSI, 0), reg.X0)
				ctx.MOVUPS(m(reg.RSI, 16), reg.X1)
				ctx.MOVUPS(m(reg.RSI, 32), reg.X2)
			},
			want: []string{"FLDPQ (R5), (F0, F1)", "FMOVQ 32(R5), F2"},
		},
	}
	paired := func(cfg printer.Config) printer.Printer {
		cfg.ARM64PairVectorMoves = true
		return printer.NewARM64Asm(cfg)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := Print(t, foldContext(c.body), paired)
			expectLines(t, out, c.want, c.reject)
		})
	}
	t.Run("OffByDefault", func(t *testing.T) {
		out := Print(t, foldContext(cases[0].body), printer.NewARM64Asm)
		expectLines(t, out, []string{"FMOVQ (R5), F0", "FMOVQ 16(R5), F1"}, []string{"FLDPQ"})
	})
}

func BenchmarkARM64MADDFold(b *testing.B) {
	for _, n := range []int{0, 1, 128, 512} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			ctx := foldContext(func(ctx *build.Context) {
				ctx.XORQ(reg.RAX, reg.RAX)
				ctx.MOVQ(operand.U32(3), reg.R8)
				for i := range n {
					// Each add leaves R9 dead, so every pair can fold.
					ctx.MOVQ(operand.U32(i+1), reg.R9)
					ctx.IMULQ(reg.R8, reg.R9)
					ctx.ADDQ(reg.R9, reg.RAX)
				}
			})
			f, err := ctx.Result()
			if err != nil {
				b.Fatal(err)
			}
			if err := pass.Compile.Execute(f); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := printer.NewARM64Asm(printer.Config{}).Print(f); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
