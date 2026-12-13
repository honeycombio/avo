package pass_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/internal/inst"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/reg"
)

func TestPruneZeroExtendingSelfMoves(t *testing.T) {
	label := operand.LabelRef("label")
	low := reg.EAX
	cases := []struct {
		name string
		code func(ctx *build.Context)
		kept int // moves from a register to itself
	}{
		{"unknown upper half", func(ctx *build.Context) {
			ctx.MOVL(low, low)
		}, 1},
		{"zero upper half", func(ctx *build.Context) {
			ctx.ADDL(reg.ECX, low)
			ctx.MOVL(low, low)
		}, 0},
		{"another register has a zero upper half", func(ctx *build.Context) {
			ctx.ADDL(low, reg.ECX)
			ctx.MOVL(low, low)
		}, 1},
		{"64-bit write", func(ctx *build.Context) {
			ctx.ADDL(reg.ECX, low)
			ctx.ADDQ(reg.RCX, reg.RAX)
			ctx.MOVL(low, low)
		}, 1},
		{"16-bit write", func(ctx *build.Context) {
			ctx.ADDL(reg.ECX, low)
			ctx.ADDW(reg.CX, reg.AX)
			ctx.MOVL(low, low)
		}, 0},
		{"implicit 64-bit write", func(ctx *build.Context) {
			ctx.ADDL(reg.ECX, low)
			ctx.MULQ(reg.RCX)
			ctx.MOVL(low, low)
		}, 1},
		{"bit scan, which may not write", func(ctx *build.Context) {
			ctx.BSFL(reg.ECX, low)
			ctx.MOVL(low, low)
		}, 1},
		{"double shift", func(ctx *build.Context) {
			ctx.SHLL(reg.CL, reg.EDX, low)
			ctx.MOVL(low, low)
		}, 1},
		{"two in a row", func(ctx *build.Context) {
			ctx.MOVL(low, low)
			ctx.MOVL(low, low)
		}, 1},
		{"zero on one path only", func(ctx *build.Context) {
			ctx.JEQ(label)
			ctx.ADDL(reg.ECX, low)
			ctx.Label("label")
			ctx.MOVL(low, low)
		}, 1},
		{"zero on both paths", func(ctx *build.Context) {
			ctx.MOVL(reg.ECX, low)
			ctx.JEQ(label)
			ctx.ADDL(reg.ECX, low)
			ctx.Label("label")
			ctx.MOVL(low, low)
		}, 0},
		{"zero before a loop, but not after an iteration", func(ctx *build.Context) {
			ctx.MOVL(reg.ECX, low)
			ctx.Label("label")
			ctx.MOVL(low, low)
			ctx.ADDQ(reg.RCX, reg.RAX)
			ctx.JNE(label)
		}, 1},
		{"zero throughout a loop", func(ctx *build.Context) {
			ctx.MOVL(reg.ECX, low)
			ctx.Label("label")
			ctx.MOVL(low, low)
			ctx.ADDL(reg.ECX, low)
			ctx.JNE(label)
		}, 0},
		{"call", func(ctx *build.Context) {
			ctx.MOVL(reg.ECX, low)
			ctx.CALL(operand.LabelRef("·f(SB)"))
			ctx.MOVL(low, low)
		}, 1},
		{"native instruction", func(ctx *build.Context) {
			ctx.MOVL(reg.ECX, low)
			ctx.AMD64("MOVQ %0, %1", []operand.Op{reg.RCX}, []operand.Op{reg.RAX})
			ctx.MOVL(low, low)
		}, 1},

		// The allocator gives both registers of these moves the same one.
		{"virtual, upper half read", func(ctx *build.Context) {
			x, y := ctx.GP64(), ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), y.As32())
			ctx.MOVQ(y, operand.Mem{Base: reg.RCX})
		}, 1},
		{"virtual, lower half read", func(ctx *build.Context) {
			x, y := ctx.GP64(), ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), y.As32())
			ctx.MOVL(y.As32(), operand.Mem{Base: reg.RCX})
		}, 0},
		{"virtual, upper half read on one path", func(ctx *build.Context) {
			x, y := ctx.GP64(), ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), y.As32())
			ctx.JEQ(label)
			ctx.MOVQ(y, operand.Mem{Base: reg.RCX})
			ctx.Label("label")
			ctx.MOVL(y.As32(), operand.Mem{Base: reg.RCX})
		}, 1},
		{"virtual, upper half read by a 64-bit move to a vector register", func(ctx *build.Context) {
			x, y, v := ctx.GP64(), ctx.GP64(), ctx.XMM()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), y.As32())
			ctx.MOVD(y.As32(), v)
			ctx.MOVOU(v, operand.Mem{Base: reg.RCX})
		}, 1},
		{"virtual, upper half not read by a 32-bit move to a vector register", func(ctx *build.Context) {
			x, y, v := ctx.GP64(), ctx.GP64(), ctx.XMM()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), y.As32())
			ctx.VMOVD(y.As32(), v)
			ctx.MOVOU(v, operand.Mem{Base: reg.RCX})
		}, 0},
		{"virtual, two in a row of which the last is read", func(ctx *build.Context) {
			x := ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVL(x.As32(), x.As32())
			ctx.MOVL(x.As32(), x.As32())
			ctx.MOVQ(x, operand.Mem{Base: reg.RCX})
		}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			c.code(ctx)
			ctx.RET()
			f, err := ctx.Result()
			if err != nil {
				t.Fatal(err)
			}
			if err := pass.Compile.Execute(f); err != nil {
				t.Fatal(err)
			}
			kept := 0
			for _, i := range f.Functions()[0].Instructions() {
				if i.Opcode == "MOVL" && i.Operands[0] == i.Operands[1] {
					kept++
				}
			}
			if kept != c.kept {
				t.Errorf("%d moves remain; expect %d", kept, c.kept)
			}
		})
	}
}

func TestReplaceSelfExchanges(t *testing.T) {
	cases := []struct {
		name   string
		code   func(ctx *build.Context, x, y reg.GPVirtual)
		expect []string
	}{
		{"upper half read", func(ctx *build.Context, x, _ reg.GPVirtual) {
			ctx.XCHGL(x.As32(), x.As32())
			ctx.MOVQ(x, operand.Mem{Base: reg.RCX})
		}, []string{"MOVL"}},
		{"upper half not read", func(ctx *build.Context, x, _ reg.GPVirtual) {
			ctx.XCHGL(x.As32(), x.As32())
			ctx.MOVW(x.As16(), operand.Mem{Base: reg.RCX})
		}, nil},
		{"different registers", func(ctx *build.Context, x, y reg.GPVirtual) {
			ctx.XCHGL(x.As32(), y.As32())
			ctx.MOVQ(x, operand.Mem{Base: reg.RCX})
		}, []string{"XCHGL"}},
		{"64-bit", func(ctx *build.Context, x, _ reg.GPVirtual) {
			ctx.XCHGQ(x, x)
			ctx.MOVQ(x, operand.Mem{Base: reg.RCX})
		}, []string{"XCHGQ"}},
		{"physical register", func(ctx *build.Context, _, _ reg.GPVirtual) {
			ctx.XCHGL(reg.EAX, reg.EAX)
		}, []string{"XCHGL"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			x, y := ctx.GP64(), ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, x)
			ctx.MOVQ(operand.Mem{Base: reg.RCX}, y)
			c.code(ctx, x, y)
			ctx.RET()
			f, err := ctx.Result()
			if err != nil {
				t.Fatal(err)
			}
			if err := pass.Compile.Execute(f); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, i := range f.Functions()[0].Instructions() {
				if i.Opcode == "MOVL" || strings.HasPrefix(i.Opcode, "XCHG") {
					got = append(got, i.Opcode)
				}
			}
			if !slices.Equal(got, c.expect) {
				t.Errorf("got %v; expect %v", got, c.expect)
			}
		})
	}
}

// TestZeroExtendsTested checks that tests/alloc/zeroext runs every instruction
// that the pass takes to clear the upper half of its destination.
func TestZeroExtendsTested(t *testing.T) {
	asm, err := os.ReadFile("../tests/alloc/zeroext/zeroext.s")
	if err != nil {
		t.Fatal(err)
	}
	tested := map[string]bool{}
	for _, field := range strings.Fields(string(asm)) {
		tested[field] = true
	}
	for _, i := range inst.Instructions {
		if pass.ZeroExtends(i.Opcode) && !tested[i.Opcode] {
			t.Errorf("%s is not tested", i.Opcode)
		}
	}
}
