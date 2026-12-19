package pass_test

import (
	"slices"
	"testing"

	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/reg"
)

// TestPassedRegisters checks that a virtual register does not replace a physical
// one that holds an argument or result of another function.
func TestPassedRegisters(t *testing.T) {
	call := func(ctx *build.Context) { ctx.CALL(operand.LabelRef("g<>(SB)")) }
	set := func(ctx *build.Context) { ctx.MOVQ(operand.U32(1), reg.RAX) }
	cases := []struct {
		Name     string
		Internal bool
		Build    func(ctx *build.Context, use func())
		Shared   bool // whether the virtual register in use can be AX
	}{
		{"Argument", false, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			call(ctx)
			ctx.RET()
		}, false},
		{"ArgumentOnOnePath", false, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			ctx.JNE(operand.LabelRef("end"))
			call(ctx)
			ctx.Label("end")
			ctx.RET()
		}, false},
		{"SetLater", false, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			set(ctx)
			call(ctx)
			ctx.RET()
		}, true},
		{"ResultToArgument", false, func(ctx *build.Context, use func()) {
			set(ctx)
			call(ctx)
			use()
			call(ctx)
			ctx.RET()
		}, false},
		{"AfterCalls", false, func(ctx *build.Context, use func()) {
			set(ctx)
			call(ctx)
			use()
			ctx.RET()
		}, true},
		{"TailCall", false, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			ctx.JMP(operand.LabelRef("g<>(SB)"))
		}, false},
		{"Result", true, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			ctx.RET()
		}, false},
		{"ResultUnchanged", true, func(ctx *build.Context, use func()) {
			ctx.TESTQ(reg.RAX, reg.RAX) // an argument
			use()
			ctx.RET()
		}, false},
		{"DeclaredNoArgument", false, func(ctx *build.Context, use func()) {
			ctx.NoRegisterArguments()
			set(ctx)
			use()
			call(ctx)
			ctx.RET()
		}, true},
		{"DeclaredNoArgumentOfTailCall", false, func(ctx *build.Context, use func()) {
			ctx.NoRegisterArguments()
			set(ctx)
			use()
			ctx.JMP(operand.LabelRef("g<>(SB)"))
		}, true},
		{"DeclaredNoArgumentButResult", true, func(ctx *build.Context, use func()) {
			ctx.NoRegisterArguments()
			set(ctx)
			use()
			ctx.RET()
		}, false},
		{"NotInternal", false, func(ctx *build.Context, use func()) {
			set(ctx)
			use()
			ctx.RET()
		}, true},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			if c.Internal {
				ctx.InternalFunction("f")
			} else {
				ctx.Function("f")
			}
			v := ctx.GP64()
			c.Build(ctx, func() {
				ctx.MOVQ(operand.Mem{Base: reg.RDI}, v)
				ctx.MOVQ(v, operand.Mem{Base: reg.RDI, Disp: 8})
			})
			f, err := ctx.Result()
			if err != nil {
				t.Fatal(err)
			}
			if err := pass.Compile.Execute(f); err != nil {
				t.Fatal(err)
			}
			shared := slices.ContainsFunc(f.Functions()[0].Instructions(), func(i *ir.Instruction) bool {
				if i.Opcode != "MOVQ" {
					return false
				}
				_, load := i.Operands[0].(operand.Mem)
				return load && i.Operands[1] == reg.RAX
			})
			if shared != c.Shared {
				t.Errorf("AX is shared: %v; expect %v", shared, c.Shared)
			}
		})
	}
}

// TestNoRegisterArgumentsErrors checks that the declaration is rejected if it is
// false, as far as avo can tell.
func TestNoRegisterArgumentsErrors(t *testing.T) {
	cases := []struct {
		Name   string
		Call   func(ctx *build.Context)
		Callee func(ctx *build.Context)
		Want   string
	}{
		{
			"Argument",
			func(ctx *build.Context) { ctx.CALL(operand.LabelRef("g<>(SB)")); ctx.RET() },
			func(ctx *build.Context) { ctx.ADDQ(reg.RAX, reg.RDX); ctx.MOVQ(reg.RDX, operand.Mem{Base: reg.RSP}) },
			"function f: NoRegisterArguments: g<>(SB) reads AX, DX, which it has not written to",
		},
		{
			"TailCall",
			func(ctx *build.Context) { ctx.JMP(operand.LabelRef("g<>(SB)")) },
			func(ctx *build.Context) { ctx.MOVOU(reg.X3, operand.Mem{Base: reg.RSP}) },
			"function f: NoRegisterArguments: g<>(SB) reads X3, which it has not written to",
		},
		{
			"Written",
			func(ctx *build.Context) { ctx.CALL(operand.LabelRef("g<>(SB)")); ctx.RET() },
			func(ctx *build.Context) { ctx.XORL(reg.EAX, reg.EAX); ctx.ADDQ(reg.RAX, reg.RAX) },
			"",
		},
		{
			"BasePointer",
			func(ctx *build.Context) { ctx.CALL(operand.LabelRef("g<>(SB)")); ctx.RET() },
			func(ctx *build.Context) { ctx.PUSHQ(reg.RBP); ctx.POPQ(reg.RBP) },
			"",
		},
		{
			"OtherFile",
			func(ctx *build.Context) { ctx.CALL(operand.LabelRef("runtime·memmove(SB)")); ctx.RET() },
			func(ctx *build.Context) { ctx.MOVQ(reg.RAX, reg.RDX) },
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.NoRegisterArguments()
			c.Call(ctx)
			ctx.InternalFunction("g")
			c.Callee(ctx)
			ctx.RET()
			expectCompileError(t, ctx, c.Want)
		})
	}
}

func TestNoRegisterArgumentsABI0(t *testing.T) {
	const target = operand.LabelRef("·g<ABI0>(SB)")
	for _, c := range []struct {
		Name string
		Call func(*build.Context)
	}{
		{"Call", func(ctx *build.Context) { ctx.CALL(target); ctx.RET() }},
		{"TailCall", func(ctx *build.Context) { ctx.JMP(target) }},
	} {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.NoRegisterArguments()
			c.Call(ctx)
			ctx.Function("g")
			ctx.ADDQ(reg.RAX, reg.RAX)
			ctx.RET()
			expectCompileError(t, ctx, "function f: NoRegisterArguments: ·g<ABI0>(SB) reads AX, which it has not written to")
		})
	}
}

func TestBareABISelector(t *testing.T) {
	for _, name := range []string{"g<ABI0>", "g<ABIInternal>"} {
		target := operand.LabelRef(name + "(SB)")
		t.Run(name+"/RegisterArgument", func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.NoRegisterArguments()
			ctx.CALL(target)
			ctx.RET()
			ctx.Function(name)
			ctx.ADDQ(reg.RAX, reg.RAX)
			ctx.RET()
			expectCompileError(t, ctx, "function f: NoRegisterArguments: "+target.Asm()+" reads AX, which it has not written to")
		})
		t.Run(name+"/Leaf", func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.XORQ(reg.RBP, reg.RBP)
			ctx.CALL(target)
			ctx.RET()
			ctx.Function(name)
			ctx.RET()
			expectCompileError(t, ctx, "")
		})
	}
}

// TestAllocationErrorNamesPassedRegisters checks that the author learns which
// registers are not available, and what to do about it.
func TestAllocationErrorNamesPassedRegisters(t *testing.T) {
	const bp = "BP is not available, as the function uses CALL"
	reserved := func(rs string) string {
		return "function f: failed to allocate registers (in parts of the function, virtual registers cannot use " + rs + ", as another function may read what was written there"
	}
	const hint = "; if those it calls have no arguments in registers, use NoRegisterArguments"
	cases := []struct {
		Name     string
		Internal bool
		Declare  bool
		End      func(ctx *build.Context)
		Want     string
	}{
		{"Call", false, false, func(ctx *build.Context) { ctx.CALL(operand.LabelRef("runtime·memmove(SB)")); ctx.RET() }, reserved("SI, DI") + hint + "; " + bp + ")"},
		{"TailCall", false, false, func(ctx *build.Context) { ctx.JMP(operand.LabelRef("·g(SB)")) }, reserved("SI, DI") + hint + ")"},
		{"Result", true, false, func(ctx *build.Context) { ctx.RET() }, reserved("SI, DI") + ")"},
		{"Declared", false, true, func(ctx *build.Context) { ctx.CALL(operand.LabelRef("runtime·memmove(SB)")); ctx.RET() }, ""},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			if c.Internal {
				ctx.InternalFunction("f")
			} else {
				ctx.Function("f")
			}
			if c.Declare {
				ctx.NoRegisterArguments()
			}
			ctx.JNE(operand.LabelRef("use"))
			ctx.XORQ(reg.RDI, reg.RDI) // not for another function
			ctx.XORQ(reg.RSI, reg.RSI)
			ctx.Label("use")
			var vs []reg.GPVirtual
			for range 14 {
				vs = append(vs, ctx.GP64())
				ctx.MOVQ(operand.U32(1), vs[len(vs)-1])
			}
			for _, v := range vs {
				ctx.MOVQ(v, operand.NewStackAddr(0))
			}
			c.End(ctx)
			expectCompileError(t, ctx, c.Want)
		})
	}
}

// expectCompileError checks the error from compiling a program, or that there is none
// if it is empty.
func expectCompileError(t *testing.T, ctx *build.Context, want string) {
	t.Helper()
	f, err := ctx.Result()
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	if err := pass.Compile.Execute(f); err != nil {
		got = err.Error()
	}
	if got != want {
		t.Errorf("got error %q\nexpect %q", got, want)
	}
}

// TestPreservedForCallers checks that a virtual register in a function does not use
// a physical register that a caller in the same file holds a value in across the
// call, when the function itself does not write to it.
func TestPreservedForCallers(t *testing.T) {
	// busy uses all general-purpose registers but two, AX and one more, so that
	// the allocator would take DI if nothing protected it.
	busy := func(ctx *build.Context) {
		var vs []reg.GPVirtual
		for range 13 {
			vs = append(vs, ctx.GP64())
			ctx.MOVQ(operand.U32(1), vs[len(vs)-1])
		}
		for _, v := range vs {
			ctx.ADDQ(v, reg.RAX)
		}
	}
	readDI := func(ctx *build.Context) { ctx.MOVQ(operand.Mem{Base: reg.RDI}, reg.RCX) }
	cases := []struct {
		Name    string
		Caller  func(ctx *build.Context)
		G, H    func(ctx *build.Context) // bodies, before their RET or JMP
		GJumpsH bool
		Busy    string // the function that must leave DI alone
	}{
		{"LiveAfterCall", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("g<>(SB)"))
			readDI(ctx)
			ctx.RET()
		}, busy, readDI, false, "g"},
		{"PassedAfterCall", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("g<>(SB)"))
			ctx.JMP(operand.LabelRef("h<>(SB)"))
		}, busy, readDI, false, "g"},
		{"TailCallReturnsToCaller", func(ctx *build.Context) {
			ctx.CALL(operand.LabelRef("g<>(SB)"))
			readDI(ctx)
			ctx.RET()
		}, func(*build.Context) {}, busy, true, "h"},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.NoLocalPointers()
			ctx.AllocLocal(8)
			ctx.MOVQ(operand.NewParamAddr("p", 0), reg.RDI)
			c.Caller(ctx)
			ctx.InternalFunction("g")
			c.G(ctx)
			if c.GJumpsH {
				ctx.JMP(operand.LabelRef("h<>(SB)"))
			} else {
				ctx.RET()
			}
			ctx.InternalFunction("h")
			c.H(ctx)
			ctx.RET()
			expectLeftAlone(t, ctx, c.Busy, reg.RDI)
		})
	}
}

// TestPreservedForCallersABI0 checks the same for a package function that the
// caller refers to with the ABI0 selector, which names the function that the
// assembler defines without one.
func TestPreservedForCallersABI0(t *testing.T) {
	for _, target := range []string{"·g<ABI0>(SB)", "·g(SB)", "·g<ABI0>+0(SB)"} {
		t.Run(target, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.NoLocalPointers()
			ctx.AllocLocal(8)
			ctx.MOVQ(operand.NewParamAddr("p", 0), reg.RDI)
			ctx.CALL(operand.LabelRef(target))
			ctx.MOVQ(operand.Mem{Base: reg.RDI}, reg.RCX)
			ctx.RET()
			ctx.Function("g")
			var vs []reg.GPVirtual
			for range 13 {
				vs = append(vs, ctx.GP64())
				ctx.MOVQ(operand.U32(1), vs[len(vs)-1])
			}
			for _, v := range vs {
				ctx.ADDQ(v, reg.RAX)
			}
			ctx.RET()
			expectLeftAlone(t, ctx, "g", reg.RDI)
		})
	}
}

// expectLeftAlone compiles a program and checks that the function named does not
// use r.
func expectLeftAlone(t *testing.T, ctx *build.Context, name string, r reg.Physical) {
	t.Helper()
	f, err := ctx.Result()
	if err != nil {
		t.Fatal(err)
	}
	if err := pass.Compile.Execute(f); err != nil {
		t.Fatal(err)
	}
	for _, fn := range f.Functions() {
		if fn.Name != name {
			continue
		}
		for _, i := range fn.Instructions() {
			if slices.ContainsFunc(i.Registers(), func(u reg.Register) bool { return u.ID() == r.ID() }) {
				t.Errorf("%s: %s uses %s, which the caller needs", fn.Name, i.Opcode, r.Asm())
			}
		}
	}
}
