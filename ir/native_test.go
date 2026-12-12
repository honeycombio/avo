package ir_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

func TestNewNative(t *testing.T) {
	type ops = []operand.Op
	cases := []struct {
		name   string
		arch   string
		text   string
		reads  ops
		writes ops
		err    string // substring, or empty if valid
	}{
		{"Store", "arm64", "STP (%0, %0), 16(%1)", ops{reg.RAX, reg.RBX}, nil, ""},
		{"Writeback", "arm64", "MOVD.P 8(%0), %2", ops{reg.RAX}, ops{reg.RAX, reg.RBX}, ""},
		{"FView", "arm64", "FLDPQ (%0), (%F1, %F2)", ops{reg.RAX}, ops{reg.X0, reg.X1}, ""},
		{"NotABranch", "arm64", "BIC %0, %1, %2", ops{reg.RAX, reg.RBX}, ops{reg.RCX}, ""},
		{"FixedRegister", "amd64", "BYTE $0x0f; BYTE $0x0d; BYTE $0x0f", ops{reg.RDI}, nil, ""},
		{"HexConstant", "arm64", "MOVD $0xF0, %0", nil, ops{reg.RAX}, ""},

		{"Memory", "arm64", "MOVD %0, %1", ops{operand.Mem{Base: reg.RAX}}, ops{reg.RBX}, "not a register"},
		{"StackPointer", "arm64", "MOVD %0, %1", ops{reg.StackPointer}, ops{reg.RBX}, "cannot use SP"},
		{"Opmask", "arm64", "MOVD %0, %1", ops{reg.K1}, ops{reg.RBX}, "no equivalent"},
		{"HighByte", "arm64", "MOVD %0, %1", ops{reg.AH}, ops{reg.RBX}, "no equivalent"},
		{"WideVector", "arm64", "VMOV %0.B16, %1.B16", ops{reg.Y0}, ops{reg.X1}, "16 bytes"},
		{"PartialWrite", "arm64", "MOVBU (%0), %1", ops{reg.RAX}, ops{reg.BL}, "64-bit register"},
		{"Write32", "arm64", "MOVW (%0), %1", ops{reg.RAX}, ops{reg.EBX}, "64-bit register"},
		{"Read8", "arm64", "ADD $1, %0, %1", ops{reg.AL}, ops{reg.RBX}, "64-bit register"},
		{"Read32", "arm64", "ADD $1, %0, %1", ops{reg.EAX}, ops{reg.RBX}, "64-bit register"},
		{"NarrowAMD64", "amd64", "MOVBLZX %0, %1", ops{reg.AL}, ops{reg.EBX}, ""},
		{"BaseNotWritten", "arm64", "MOVD.P 8(%0), %1", ops{reg.RAX}, ops{reg.RBX}, "updates its base register %0"},
		{"StoreBaseNotWritten", "arm64", "STP.W (%0, %0), 16(%1)", ops{reg.RAX, reg.RBX}, nil, "updates its base register %1"},
		{"StoreBaseWritten", "arm64", "STP.W (%0, %0), 16(%1)", ops{reg.RAX, reg.RBX}, ops{reg.RBX}, ""},
		{"LaterBaseNotWritten", "arm64", "NOOP; MOVD.P 8(%0), %1", ops{reg.RAX}, ops{reg.RBX}, "updates its base register %0"},
		{"WritebackNoBase", "arm64", "MOVD.P %0, %1", ops{reg.RAX}, ops{reg.RBX}, "no base register"},
		{"BaseNotRead", "arm64", "FSTPQ.P (%F0, %F0), 32(%1)", ops{reg.X0}, ops{reg.RAX}, "reads %1 for its address"},
		{"AddressNotRead", "arm64", "MOVD %0, (%1)", ops{reg.RAX}, ops{reg.RBX}, "reads %1 for its address"},
		{"IndexNotRead", "arm64", "MOVD (%0)(%1<<3), %1", ops{reg.RAX}, ops{reg.RBX}, "reads %1 for its address"},
		{"IndexNotReadAMD64", "amd64", "MOVQ (%0)(%1*8), %1", ops{reg.RAX}, ops{reg.RBX}, "reads %1 for its address"},
		{"LaterAddressNotRead", "arm64", "NOOP; MOVD (%0), %1", nil, ops{reg.RAX, reg.RBX}, "reads %0 for its address"},
		{"IndexRead", "arm64", "MOVD (%0)(%1<<3), %2", ops{reg.RAX, reg.RBX}, ops{reg.RBX}, ""},
		{"AddressWrittenEarlier", "arm64", "MOVD (%0), %1; MOVD (%1), %1", ops{reg.RAX}, ops{reg.RBX}, ""},
		{"AccumulatorNotRead", "arm64", "MADD %0, %2, %1, %2", ops{reg.RAX, reg.RBX}, ops{reg.RCX}, "reads %2, so it must be"},
		{"AccumulatorRead", "arm64", "MADD %0, %2, %1, %2", ops{reg.RAX, reg.RBX, reg.RCX}, ops{reg.RCX}, ""},
		{"StoredNotRead", "arm64", "STP (%1, %1), (%0)", ops{reg.RAX}, ops{reg.RBX}, "reads %1, so it must be"},
		{"ListNotRead", "arm64", "VTBL %0.B16, [%1.B16], %1.B16", ops{reg.X0}, ops{reg.X1}, "reads %1, so it must be"},
		{"SourceWrittenEarlier", "arm64", "MOVD (%0), %1; ADD %1, %0, %1", ops{reg.RAX}, ops{reg.RBX}, ""},
		{"LoadList", "arm64", "VLD1.P 32(%0), [%2.B16, %3.B16]", ops{reg.RAX}, ops{reg.RAX, reg.X1, reg.X2}, ""},
		{"StoreExclusive", "arm64", "STLXR %0, (%1), %2", ops{reg.RAX, reg.RBX}, ops{reg.RCX}, ""},
		{"Zero", "arm64", "EOR %0, %0, %0", nil, ops{reg.RAX}, ""},
		{"ZeroVector", "arm64", "VEOR %0.B16, %0.B16, %0.B16", nil, ops{reg.X0}, ""},
		{"ZeroAMD64", "amd64", "VPXOR %0, %0, %0", nil, ops{reg.X0}, ""},
		{"ShiftedNotZero", "arm64", "EOR %0<<1, %0, %0", nil, ops{reg.RAX}, "reads %0, so it must be"},
		{"IncrementNotRead", "arm64", "ADD $1, %0, %0", nil, ops{reg.RAX}, "reads %0, so it must be"},
		{"DoubleNotRead", "arm64", "ADD %0, %0, %0", nil, ops{reg.RAX}, "reads %0, so it must be"},
		{"OnesAMD64", "amd64", "PCMPEQB %0, %0", nil, ops{reg.X0}, ""},
		{"SourceNotReadAMD64", "amd64", "VPADDD %0, %1, %1", ops{reg.X0}, ops{reg.X1}, "reads %1, so it must be"},
		{"TwoResultsAMD64", "amd64", "MULXQ %0, %2, %3", ops{reg.RBX, reg.RDX}, ops{reg.RAX, reg.RCX}, ""},
		{"NotZero", "arm64", "VEOR %0.B16, %1.B16, %1.B16", ops{reg.X0}, ops{reg.X1}, "reads %1, so it must be"},
		{"RegisterPair", "arm64", "LDP (%0), (%1, %2)", ops{reg.RAX}, ops{reg.RBX, reg.RCX}, ""},
		{"Newline", "arm64", "MOVD %0, %1\nRET", ops{reg.RAX}, ops{reg.RBX}, "single line"},
		{"Comment", "arm64", "MOVD %0, %1 // copy", ops{reg.RAX}, ops{reg.RBX}, "comment"},
		{"Directive", "arm64", "#define X", nil, nil, "not an instruction name"},
		{"Empty", "arm64", "", nil, nil, "not an instruction name"},
		{"BranchARM64", "arm64", "CBZ %0, loop", ops{reg.RAX}, nil, "control flow"},
		{"BranchAMD64", "amd64", "ADDQ %0, %1; JNE loop", ops{reg.RAX}, ops{reg.RBX}, "control flow"},
		{"CallARM64", "arm64", "BL runtime·memmove(SB)", nil, nil, "control flow"},
		{"TransactionAMD64", "amd64", "XBEGIN loop", nil, nil, "control flow"},
		{"FarJumpAMD64", "amd64", "LJMP x", nil, nil, "control flow"},
		{"FarReturnAMD64", "amd64", "RETFQ", nil, nil, "control flow"},
		{"DuffCopyAMD64", "amd64", "DUFFCOPY $0", ops{reg.RSI, reg.RDI}, nil, "control flow"},
		{"HypervisorCallARM64", "arm64", "HVC $0", nil, nil, "control flow"},
		{"SignLinkRegister", "arm64", "PACIASP", nil, nil, "does not name"},
		{"AuthenticateR17", "arm64", "AUTIA1716", nil, nil, "does not name"},
		{"PushAMD64", "amd64", "PUSHQ %0", ops{reg.RAX}, nil, "stack pointer"},
		{"AdjustStackAMD64", "amd64", "ADJSP $8", nil, nil, "stack pointer"},
		{"PopFlagsAMD64", "amd64", "POPFQ", nil, nil, "stack pointer"},
		{"PopulationCountAMD64", "amd64", "POPCNTQ %0, %1", ops{reg.RAX}, ops{reg.RBX}, ""},
		{"Text", "arm64", "TEXT ·x(SB), $0-0", nil, nil, "directive"},
		{"PCRelative", "arm64", "ADR 2(PC), %0", nil, ops{reg.RAX}, "names register PC"},
		{"OutOfRange", "arm64", "MOVD %0, %2", ops{reg.RAX}, ops{reg.RBX}, "%2 has no operand"},
		{"FViewOfGP", "arm64", "FMOVD %F0, %1", ops{reg.RAX}, ops{reg.RBX}, "only for arm64 vector"},
		{"FViewOnAMD64", "amd64", "MOVOU %F0, %1", ops{reg.X0}, ops{reg.X1}, "only for arm64 vector"},
		{"StrayPercent", "arm64", "MOVD %s, %0", ops{reg.RAX}, nil, "operand number"},
		{"NamedARM64", "arm64", "ADD $1, R15, %0", nil, ops{reg.RAX}, "names register R15"},
		{"NumberedARM64", "arm64", "MOVD R(15), %0", nil, ops{reg.RAX}, "names register R("},
		{"NamedSVE", "arm64", "ZEOR Z0.D, Z0.D, Z0.D", nil, nil, "names register Z0"},
		{"NamedPredicate", "arm64", "PPTRUE P1.D", nil, nil, "names register P1"},
		{"NamedPredicateCounter", "arm64", "PPTRUE PN8.D", nil, nil, "names register PN8"},
		{"NamedAMD64", "amd64", "MOVOU X3, (%0)", ops{reg.RAX}, nil, "names register X3"},
		{"NamedIndexAMD64", "amd64", "MOVQ (%0)(CX*1), %1", ops{reg.RAX}, ops{reg.RBX}, "names register CX"},
		{"UnusedOperand", "arm64", "MOVD %0, (%0)", ops{reg.RAX, reg.RBX}, nil, "%1 is not used"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ir.NewNative(c.arch, c.text, c.reads, c.writes)
			switch {
			case c.err == "" && err != nil:
				t.Fatal(err)
			case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
				t.Fatalf("error %v; want one containing %q", err, c.err)
			}
		})
	}
}

func TestNativeFormat(t *testing.T) {
	i, err := ir.NewNative("amd64", "MOVQ %0, %1; ADDQ %1, %1", []operand.Op{reg.RAX}, []operand.Op{reg.RBX})
	if err != nil {
		t.Fatal(err)
	}
	name := func(r reg.Register, _ byte) string { return r.Asm() }
	got, err := i.Native.Format("amd64", i.Operands, name)
	if want := [][2]string{{"MOVQ", "AX, BX"}, {"ADDQ", "BX, BX"}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Format = %q, %v; want %q", got, err, want)
	}
	if _, err := i.Native.Format("arm64", i.Operands, name); err == nil {
		t.Error("formatted an amd64 instruction as arm64")
	}
}
