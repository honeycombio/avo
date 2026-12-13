package pass_test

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

func TestTailCalls(t *testing.T) {
	const other = operand.LabelRef("·other(SB)")
	cases := []struct {
		Name   string
		Build  func(*build.Context) // a function f
		Expect string               // the end of the output, or an error
	}{
		{"Jump", func(ctx *build.Context) { ctx.JMP(other) }, "TEXT ·f(SB), $0\n\tRET ·other(SB)\n"},
		{"Frame", func(ctx *build.Context) {
			ctx.AllocLocal(16)
			ctx.JMP(other)
		}, "TEXT ·f(SB), $16\n\tRET ·other(SB)\n"},
		// Another path follows. x is not needed on this one.
		{"OnePath", func(ctx *build.Context) {
			x := ctx.GP64()
			ctx.MOVQ(operand.Mem{Base: reg.RBX}, x)
			ctx.TESTQ(x, x)
			ctx.JNE(operand.LabelRef("more"))
			ctx.JMP(other)
			ctx.Label("more")
			ctx.MOVQ(x, operand.Mem{Base: reg.RBX})
			ctx.RET()
		}, "\tRET   ·other(SB)\n\nmore:\n\tMOVQ AX, (BX)\n\tRET\n"},
		{"Label", func(ctx *build.Context) {
			ctx.Label("loop")
			ctx.JMP(operand.LabelRef("loop"))
		}, "loop:\n\tJMP loop\n"},
		{"Conditional", func(ctx *build.Context) {
			ctx.JNE(other)
			ctx.RET()
		}, "function f: JNE ·other(SB): a conditional jump cannot leave the function; use it to jump over a JMP"},
		// What f calls is not a leaf, so the stack may grow.
		{"CalleeJumps", func(ctx *build.Context) {
			ctx.AllocLocal(8)
			ctx.CALL(operand.LabelRef("·g(SB)"))
			ctx.RET()
			ctx.Function("g")
			ctx.Attributes(attr.NOSPLIT)
			ctx.JMP(other)
		}, "use NoLocalPointers"},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			c.Build(ctx)
			f, err := ctx.Result()
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if err := pass.Compile.Execute(f); err != nil {
				got = err.Error()
			} else if b, err := printer.NewGoAsm(printer.NewGoRunConfig()).Print(f); err != nil {
				t.Fatal(err)
			} else {
				got = string(b)
			}
			if !strings.HasSuffix(got, c.Expect) {
				t.Errorf("got:\n%s\nexpect at the end:\n%s", got, c.Expect)
			}
		})
	}
}
