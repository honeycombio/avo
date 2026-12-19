package pass_test

import (
	"strings"
	"testing"

	"github.com/honeycombio/avo/attr"
	"github.com/honeycombio/avo/build"
	"github.com/honeycombio/avo/internal/inst"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/reg"
)

func TestZeroExtend32BitOutputs(t *testing.T) {
	collection := reg.NewCollection()
	v16 := collection.GP16()
	v32 := collection.GP32()

	i := &ir.Instruction{
		Outputs: []operand.Op{
			reg.R8B,
			reg.R9W,
			reg.R10L,
			reg.R11,
			v16,
			v32,
		},
	}

	err := pass.ZeroExtend32BitOutputs(i)
	if err != nil {
		t.Fatal(err)
	}

	got := i.Outputs
	expect := []reg.Register{
		reg.R8B,
		reg.R9W,
		reg.R10, // converted from R10L
		reg.R11,
		v16,
		v32.As64(), // converted from 32-bit
	}

	if len(expect) != len(got) {
		t.Fatal("length mismatch")
	}

	for j := range got {
		r, ok := got[j].(reg.Register)
		if !ok {
			t.Fatalf("expected register; got %s", got[j].Asm())
		}

		if !reg.Equal(expect[j], r) {
			t.Fatalf("got %s; expect %s", expect[j].Asm(), r.Asm())
		}
	}
}

func TestLivenessBasic(t *testing.T) {
	// Build: a = 1, b = 2, a = a+b
	ctx := build.NewContext()
	ctx.Function("add")
	a := ctx.GP64()
	b := ctx.GP64()
	ctx.MOVQ(operand.U64(1), a)
	ctx.MOVQ(operand.U64(2), b)
	ctx.ADDQ(a, b)

	AssertLiveness(t, ctx,
		[][]reg.Register{
			{},
			{a},
			{a, b},
		},
		[][]reg.Register{
			{a},
			{a, b},
			{},
		},
	)
}

func TestLivenessCancellingInputs(t *testing.T) {
	cases := []struct {
		Name   string
		Build  func(*build.Context)
		LiveIn []reg.Register
	}{
		{"unmasked", func(ctx *build.Context) { ctx.VPSUBB(reg.X1, reg.X1, reg.X2) }, nil},
		{"merging", func(ctx *build.Context) { ctx.VPSUBB(reg.X1, reg.X1, reg.K1, reg.X2) }, []reg.Register{reg.K1, reg.X2}},
		{"zeroing", func(ctx *build.Context) { ctx.VPSUBB_Z(reg.X1, reg.X1, reg.K1, reg.X2) }, []reg.Register{reg.K1}},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("cancel")
			c.Build(ctx)
			AssertLiveness(t, ctx, [][]reg.Register{c.LiveIn}, [][]reg.Register{{}})
		})
	}
}

func AssertLiveness(t *testing.T, ctx *build.Context, in, out [][]reg.Register) *ir.Function {
	t.Helper()
	fn := ConstructLiveness(t, ctx)
	is := fn.Instructions()

	if len(in) != len(is) || len(out) != len(is) {
		t.Fatalf("%d instructions: %d/%d in/out expectations", len(is), len(in), len(out))
	}

	for idx, i := range is {
		AssertRegistersMatchSet(t, in[idx], i.LiveIn)
		AssertRegistersMatchSet(t, out[idx], i.LiveOut)
	}

	return fn
}

func AssertRegistersMatchSet(t *testing.T, rs []reg.Register, s reg.MaskSet) {
	t.Helper()
	if !s.Equals(reg.NewMaskSetFromRegisters(rs)) {
		var got []reg.ID
		for _, r := range rs {
			got = append(got, r.ID())
		}
		t.Fatalf("register slice does not match set: %#v and %#v", got, s)
	}
}

func ConstructLiveness(t *testing.T, ctx *build.Context) *ir.Function {
	t.Helper()
	return BuildFunction(t, ctx, pass.LabelTarget, pass.CFG, pass.Liveness)
}

func TestAllocateRegistersBasePointerDeprioritized(t *testing.T) {
	// Construct a function that requires n general-purpose registers all live
	// at once. Choose n to be the maximal possible number of registers without
	// touching the base pointer.
	n := 14

	ctx := build.NewContext()
	ctx.Function("sum")
	ctx.SignatureExpr("func() uint64")

	x := make([]reg.GPVirtual, n)
	for i := range n {
		x[i] = ctx.GP64()
		ctx.MOVQ(operand.U64(i), x[i])
	}

	for i := 1; i < n; i++ {
		ctx.ADDQ(x[i], x[0])
	}

	ctx.Store(x[0], ctx.ReturnIndex(0))
	ctx.RET()

	// Build and compile the function up to register allocation.
	fn := BuildFunction(t, ctx, pass.LabelTarget, pass.CFG, pass.Liveness, pass.AllocateRegisters, pass.BindRegisters)

	// Verify this function uses n registers, but not the base pointer.
	ps := map[reg.Physical]bool{}
	for _, i := range fn.Instructions() {
		for _, r := range i.OutputRegisters() {
			ps[reg.ToPhysical(r)] = true
		}
	}

	if len(ps) != n {
		t.Fatalf("expected function to require %d registers, got %d", n, len(ps))
	}

	for p := range ps {
		if (p.Info() & reg.BasePointer) != 0 {
			t.Fatal("base pointer used")
		}
	}
}

func TestDefinedness(t *testing.T) {
	ctx := build.NewContext()
	ctx.Function("test")
	a := ctx.GP64()
	b := ctx.GP64()
	c := ctx.GP64()
	d := ctx.GP64()
	ctx.MOVQ(operand.U64(1), a)
	ctx.MOVQ(c, b)
	ctx.ADDQ(a, b)
	ctx.ADDQ(a, d)
	// RAX and RBX haven't been written to by us, but they might've been assigned
	// meaningful values before the function got called. Virtual registers
	// shouldn't clobber them.
	ctx.ADDQ(reg.RAX, reg.RBX)
	ctx.NOP()

	// Ensure that 'b' is only live after it has been written to, and that 'd'
	// is never live.
	fn := AssertLiveness(t, ctx,
		[][]reg.Register{
			{reg.RAX, reg.RBX},
			{reg.RAX, reg.RBX, a},
			{reg.RAX, reg.RBX, a, b},
			{reg.RAX, reg.RBX, a},
			{reg.RAX, reg.RBX},
			{},
		},
		[][]reg.Register{
			{reg.RAX, reg.RBX, a},
			{reg.RAX, reg.RBX, a, b},
			{reg.RAX, reg.RBX, a},
			{reg.RAX, reg.RBX},
			{},
			{},
		},
	)

	is := fn.Instructions()

	AssertRegistersMatchSet(t, []reg.Register{}, is[0].Defined)
	AssertRegistersMatchSet(t, []reg.Register{a}, is[1].Defined)
	AssertRegistersMatchSet(t, []reg.Register{a, b}, is[2].Defined)
	AssertRegistersMatchSet(t, []reg.Register{a, b}, is[3].Defined)
	AssertRegistersMatchSet(t, []reg.Register{a, b, d}, is[4].Defined)
}

func TestAllocateRegistersUnreachable(t *testing.T) {
	// Registers in code that cannot be reached stay apart as elsewhere.
	ctx := build.NewContext()
	ctx.Function("unreachable")
	a, b := ctx.GP64(), ctx.GP64()
	ctx.MOVQ(operand.U64(1), a)
	ctx.JMP(operand.LabelRef("end"))
	ctx.MOVQ(operand.U64(2), b)
	ctx.MOVQ(b, operand.Mem{Base: reg.RSP})
	ctx.MOVQ(a, operand.Mem{Base: reg.RSP})
	ctx.Label("end")
	ctx.RET()

	fn := BuildFunction(t, ctx, pass.LabelTarget, pass.CFG, pass.Liveness, pass.AllocateRegisters)
	if x, y := fn.Allocation.LookupRegister(a), fn.Allocation.LookupRegister(b); x == y {
		t.Errorf("both registers are %s", x.Asm())
	}
}

func TestEnsureBasePointerCalleeSavedFrameless(t *testing.T) {
	// Construct a function that writes to the base pointer.
	ctx := build.NewContext()
	ctx.Function("clobber")
	ctx.ADDQ(reg.RAX, reg.RBP)

	// Build the function with the EnsureBasePointerCalleeSaved pass.
	fn := BuildFunction(t, ctx, pass.EnsureBasePointerCalleeSaved)

	// Since the function was frameless, expect that the pass would have
	expect := 8
	if fn.LocalSize != expect {
		t.Fatalf("expected frame size %d; got %d", expect, fn.LocalSize)
	}
}

func TestEnsureBasePointerCalleeSavedWithFrame(t *testing.T) {
	// Construct a function that writes to the base pointer, but already has a
	// stack frame.
	expect := 64

	ctx := build.NewContext()
	ctx.Function("clobber")
	ctx.AllocLocal(expect)
	ctx.ADDQ(reg.RAX, reg.RBP)

	// Build the function with the EnsureBasePointerCalleeSaved pass.
	fn := BuildFunction(t, ctx, pass.EnsureBasePointerCalleeSaved)

	// Expect that since the function already has a stack frame, there's no need to increase its size.
	if fn.LocalSize != expect {
		t.Fatalf("expected frame size %d; got %d", expect, fn.LocalSize)
	}
}

// TestEnsureBasePointerCalleeSavedCall checks that only locals that the pass
// added itself are declared to hold no pointers.
func TestEnsureBasePointerCalleeSavedCall(t *testing.T) {
	cases := []struct {
		Name   string
		Locals int
		Call   bool
		Expect bool
	}{
		{"AddedLocals", 0, true, true},
		{"AddedLocalsNoCall", 0, false, false},
		{"AuthorLocals", 8, true, false},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("clobber")
			if c.Locals > 0 {
				ctx.AllocLocal(c.Locals)
			}
			ctx.XORQ(reg.RBP, reg.RBP)
			if c.Call {
				ctx.CALL(operand.LabelRef("·callee(SB)"))
			}
			fn := BuildFunction(t, ctx, pass.EnsureBasePointerCalleeSaved)
			if fn.NoLocalPointers != c.Expect {
				t.Errorf("NoLocalPointers is %v; expect %v", fn.NoLocalPointers, c.Expect)
			}
		})
	}
}

func TestEnsureBasePointerCalleeSavedNOFRAME(t *testing.T) {
	// Construct a NOFRAME function that writes to base pointer.
	ctx := build.NewContext()
	ctx.Function("clobber")
	ctx.Attributes(attr.NOFRAME)
	ctx.ADDQ(reg.RAX, reg.RBP)

	// Build the function.
	fn := BuildFunction(t, ctx)

	// Expect the pass to fail due to NOFRAME exception.
	if err := pass.EnsureBasePointerCalleeSaved(fn); err == nil {
		t.Fatal("expected error from NOFRAME function that clobbers base pointer")
	}
}

// TestAllocateRegistersNativeOperands checks that operands of native
// instructions which liveness alone would let share a register do not.
func TestAllocateRegistersNativeOperands(t *testing.T) {
	type ops = []operand.Op
	cases := []struct {
		name string
		// add adds the instruction, with inputs p and q of which neither is
		// used again, and returns the output that is.
		add func(ctx *build.Context, p, q reg.Register) reg.Register
		// both is how many operands are both read and written.
		both int
	}{
		{"InputReadAfterOutput", func(ctx *build.Context, p, q reg.Register) reg.Register {
			s := ctx.GP64()
			ctx.ARM64("MOVD (%0), %2; ADD %1, %2, %2", ops{p, q}, ops{s})
			return s
		}, 0},
		{"Temporaries", func(ctx *build.Context, p, q reg.Register) reg.Register {
			a, b, s := ctx.GP64(), ctx.GP64(), ctx.GP64()
			ctx.AMD64("MOVQ (%0), %2; MOVQ (%1), %3; LEAQ (%2)(%3*1), %4", ops{p, q}, ops{a, b, s})
			return s
		}, 0},
		{"StoreExclusive", func(ctx *build.Context, p, q reg.Register) reg.Register {
			s := ctx.GP64()
			ctx.ARM64("STLXR %0, (%1), %2", ops{q, p}, ops{s})
			return s
		}, 0},
		{"UnusedResults", func(ctx *build.Context, p, _ reg.Register) reg.Register {
			a, b, s := ctx.GP64(), ctx.GP64(), ctx.GP64()
			ctx.ARM64("LDP.P 16(%0), (%2, %3)", ops{p}, ops{p, a, b})
			ctx.MOVQ(operand.U32(1), s)
			return s
		}, 1},
		{"FixedRegister", func(ctx *build.Context, p, _ reg.Register) reg.Register {
			s := ctx.GP64()
			ctx.MOVQ(p, reg.RAX)
			ctx.AMD64("MOVQ $1, %1; ADDQ (%0), %1", ops{reg.RAX}, ops{s})
			return s
		}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			ctx.SignatureExpr("func(p, q *uint64) uint64")
			q := ctx.Load(ctx.Param("q"), ctx.GP64())
			p := ctx.Load(ctx.Param("p"), ctx.GP64())
			ctx.Store(c.add(ctx, p, q), ctx.ReturnIndex(0))
			ctx.RET()

			fn := BuildFunction(t, ctx, pass.LabelTarget, pass.CFG, pass.Liveness, pass.AllocateRegisters, pass.BindRegisters)
			for _, i := range fn.Instructions() {
				if i.Native == nil {
					continue
				}
				rs, shared := i.Registers(), 0
				for x, r := range rs {
					for _, s := range rs[x+1:] {
						if r.Asm() == s.Asm() {
							shared++
						}
					}
				}
				if shared != c.both {
					t.Errorf("%s has %d pairs of operands in one register; want %d", i.Native.Text, shared, c.both)
				}
			}
		})
	}
}

func TestVerifyCalls(t *testing.T) {
	call := func(ctx *build.Context) { ctx.CALL(operand.LabelRef("·f(SB)")) }
	cases := []struct {
		Name    string
		Build   func(ctx *build.Context)
		WantErr bool
	}{
		{"live across", func(ctx *build.Context) {
			x := ctx.GP64()
			ctx.MOVQ(operand.U32(1), x)
			call(ctx)
			ctx.MOVQ(x, reg.RAX)
		}, true},
		{"vector live across", func(ctx *build.Context) {
			x := ctx.YMM()
			ctx.VPXOR(x, x, x)
			call(ctx)
			ctx.VMOVDQU(x, operand.Mem{Base: reg.RAX})
		}, true},
		{"live around a loop", func(ctx *build.Context) {
			n := ctx.GP64()
			ctx.MOVQ(operand.U32(8), n)
			ctx.Label("loop")
			call(ctx)
			ctx.DECQ(n)
			ctx.JNE(operand.LabelRef("loop"))
		}, true},
		{"saved and loaded", func(ctx *build.Context) {
			x, y, slot := ctx.GP64(), ctx.GP64(), ctx.AllocLocal(8)
			ctx.MOVQ(operand.U32(1), x)
			ctx.MOVQ(x, slot)
			call(ctx)
			ctx.MOVQ(slot, y)
			ctx.MOVQ(y, reg.RAX)
		}, false},
		{"loaded into the same register", func(ctx *build.Context) {
			x, slot := ctx.GP64(), ctx.AllocLocal(8)
			ctx.MOVQ(operand.U32(1), x)
			ctx.MOVQ(x, slot)
			call(ctx)
			ctx.MOVQ(slot, x)
			ctx.MOVQ(x, reg.RAX)
		}, false},
		{"not written before", func(ctx *build.Context) {
			x := ctx.XMM()
			call(ctx)
			ctx.PINSRQ(operand.Imm(0), reg.RAX, x)
			ctx.MOVOU(x, operand.Mem{Base: reg.RAX})
		}, false},
		{"physical", func(ctx *build.Context) {
			ctx.MOVQ(operand.U32(1), reg.RBX)
			call(ctx)
			ctx.MOVQ(reg.RBX, reg.RAX)
		}, false},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("f")
			c.Build(ctx)
			ctx.RET()
			fn := BuildFunction(t, ctx, pass.LabelTarget, pass.CFG, pass.Liveness)
			if err := pass.VerifyCalls(fn); (err != nil) != c.WantErr {
				t.Fatalf("got error %v, want error %v", err, c.WantErr)
			}
		})
	}
}

func TestZeroExtendVectorOutputs(t *testing.T) {
	x, y, z, k := reg.X1, reg.Y1, reg.Z1, reg.K1
	mem := operand.Mem{Base: reg.RAX}
	cases := []struct {
		Opcode string
		Output operand.Op
		Expect operand.Op
	}{
		{"VPADDQ", x, z},
		{"VPADDQ", y, z},
		{"VPADDQ", z, z},
		{"VMOVDQU", mem, mem},
		{"VMOVQ", reg.RAX, reg.RAX},
		{"VPCMPEQB", k, k},
		{"PADDQ", x, x},
		{"MOVOU", x, x},
	}
	for _, c := range cases {
		i := &ir.Instruction{Opcode: c.Opcode, Outputs: []operand.Op{c.Output}}
		if err := pass.ZeroExtendVectorOutputs(i); err != nil {
			t.Fatal(err)
		}
		if got := i.Outputs[0]; got.Asm() != c.Expect.Asm() {
			t.Errorf("%s: output %s became %s; expect %s", c.Opcode, c.Output.Asm(), got.Asm(), c.Expect.Asm())
		}
	}
}

// TestZeroExtendVectorOutputsOpcodes checks that the V prefix tells which
// instructions clear the rest of the vector registers they write.
func TestZeroExtendVectorOutputsOpcodes(t *testing.T) {
	for _, i := range inst.Instructions {
		for _, f := range i.Forms {
			for _, op := range f.Operands {
				switch op.Type {
				case "xmm", "ymm", "zmm":
				default:
					continue
				}
				clears := f.EncodingType == inst.EncodingTypeVEX || f.EncodingType == inst.EncodingTypeEVEX
				if op.Action.Write() && clears != strings.HasPrefix(i.Opcode, "V") {
					t.Errorf("%s %v has encoding type %v", i.Opcode, f.Signature(), f.EncodingType)
				}
			}
		}
	}
}

func TestVerifyLocalPointers(t *testing.T) {
	cases := []struct {
		Name       string
		Locals     int
		Declared   bool
		Target     operand.LabelRef
		Attributes attr.Attribute // of inner
		InnerCalls bool
		Error      bool
	}{
		{"External", 8, false, "·other(SB)", 0, false, true},
		{"OtherPackage", 8, false, "runtime·memmove(SB)", 0, false, true},
		{"SameNameInOtherPackage", 8, false, "other·inner(SB)", attr.NOSPLIT, false, true},
		{"Declared", 8, true, "·other(SB)", 0, false, false},
		{"NoLocals", 0, false, "·other(SB)", 0, false, false},
		{"Leaf", 8, false, "·inner(SB)", attr.NOSPLIT, false, false},
		{"LeafABI0", 8, false, "·inner<ABI0>(SB)", attr.NOSPLIT, false, false},
		{"LeafABI0ZeroOffset", 8, false, "·inner<ABI0>+0(SB)", attr.NOSPLIT, false, false},
		{"LeafThatMaySplit", 8, false, "·inner(SB)", 0, false, true},
		{"NotLeaf", 8, false, "·inner(SB)", attr.NOSPLIT, true, true},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ctx := build.NewContext()
			ctx.Function("outer")
			if c.Locals > 0 {
				ctx.AllocLocal(c.Locals)
			}
			if c.Declared {
				ctx.NoLocalPointers()
			}
			ctx.CALL(c.Target)
			ctx.RET()
			ctx.Function("inner")
			ctx.Attributes(c.Attributes)
			if c.InnerCalls {
				ctx.CALL(operand.LabelRef("·other(SB)"))
			}
			ctx.RET()
			f, err := ctx.Result()
			if err != nil {
				t.Fatal(err)
			}
			err = pass.Compile.Execute(f)
			if (err != nil) != c.Error || err != nil && !strings.Contains(err.Error(), "use NoLocalPointers") {
				t.Errorf("error %v; expect one: %v", err, c.Error)
			}
		})
	}
}
