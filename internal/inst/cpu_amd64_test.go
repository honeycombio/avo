package inst_test

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/cpu"

	"github.com/honeycombio/avo/internal/inst"
	"github.com/honeycombio/avo/internal/test"
)

// TestActionsOnCPU checks the registers that instructions are said to read and
// write against what the CPU does. Register allocation relies on them. It covers
// the forms that this CPU supports, with all of their suffixes.
func TestActionsOnCPU(t *testing.T) {
	if !cpu.X86.HasAVX {
		t.Skip("require AVX")
	}

	var forms, asm bytes.Buffer
	fmt.Fprintf(&forms, "package main\n\nconst avx512 = %v\n\nvar forms = []form{\n", cpu.X86.HasAVX512)
	fmt.Fprintf(&asm, "#include \"textflag.h\"\n")
	loadAndStore(&asm)
	var stubs bytes.Buffer
	n := 0
	for _, i := range inst.Instructions {
		if !test.Repeatable(i.Opcode) {
			continue
		}
		for _, f := range i.Forms {
			c, ok := newCPUForm(i.Opcode, f)
			if !ok {
				continue
			}
			for _, suffixes := range f.SupportedSuffixes() {
				opcode := i.Opcode
				for _, s := range suffixes {
					opcode += "." + string(s)
				}
				name := fmt.Sprintf("f%d", n)
				n++
				fmt.Fprintf(&stubs, "func %s(in, out *state)\n", name)
				fmt.Fprintf(&forms, "{name: %q, run: %s, mem: %v, in: %s, out: %s},\n",
					opcode+" "+strings.Join(f.Signature(), ", "), name, c.mem, c.in, c.out)
				c.function(&asm, name, opcode)
			}
		}
	}
	fmt.Fprintf(&forms, "}\n\n")
	t.Logf("checking %d forms; AVX-512: %v", n, cpu.X86.HasAVX512)
	if n == 0 {
		t.Fatal("no forms to check")
	}

	main, err := os.ReadFile("testdata/cpu/main.go")
	if err != nil {
		t.Fatal(err)
	}
	test.RunProgram(t, test.BuildProgram(t, map[string][]byte{
		"main.go":     main,
		"forms.go":    append(forms.Bytes(), stubs.Bytes()...),
		"asm_amd64.s": asm.Bytes(),
	}))
}

// cpuState is the bits of the registers that a form reads or writes, in the order of
// the state in testdata/cpu/main.go.
type cpuState [152]uint64

// Indexes into the state, after those of the general-purpose registers.
const (
	cpuOpmask = 16
	cpuVec    = 24 // eight words for each register
)

func (s cpuState) String() string {
	var b strings.Builder
	for i, mask := range s {
		if mask != 0 {
			fmt.Fprintf(&b, "{%d, %#x}, ", i, mask)
		}
	}
	return "[]bits{" + b.String() + "}"
}

var cpuGP = []string{"AX", "CX", "DX", "BX", "SI", "DI", "R8", "R9", "R10", "R11", "R12", "R13", "R14", "R15"}

// cpuForm is an instruction form with registers chosen for its operands.
type cpuForm struct {
	args    string
	mem     bool
	in, out cpuState
}

func newCPUForm(opcode string, f inst.Form) (*cpuForm, bool) {
	if !test.CPUSupportsAVX512(f.ISA) {
		return nil, false
	}
	c := &cpuForm{}
	gp := []string{"BX", "SI", "DI", "R8", "R9"}
	vec, opmask := 1, 1
	var args []string
	for _, op := range f.Operands {
		switch t := op.Type; t {
		case "1", "3":
			args = append(args, "$"+t)
		case "r8", "r16", "r32", "r64":
			if t == "r32" && slices.Contains([]string{"MOVD", "MOVDQ2Q", "MOVQ"}, opcode) && f.Operands[len(f.Operands)-1].Type == "xmm" {
				return nil, false // the Go assembler makes these 64-bit moves
			}
			name := gp[0]
			gp = gp[1:]
			c.addGP(name, t, op.Action)
			if t == "r8" {
				name = map[string]string{"BX": "BL", "SI": "SIB", "DI": "DIB", "R8": "R8B", "R9": "R9B"}[name]
			}
			args = append(args, name)
		case "al", "cl":
			args = append(args, strings.ToUpper(t))
			c.addImplicit(t, op.Action)
		case "ax", "eax", "rax":
			args = append(args, "AX")
			c.addImplicit(t, op.Action)
		case "xmm0":
			args = append(args, "X0")
			c.addImplicit(t, op.Action)
		case "xmm", "ymm", "zmm":
			args = append(args, fmt.Sprintf("%s%d", strings.ToUpper(t[:1]), vec))
			c.addVec(vec, t, op.Action)
			vec++
		case "k":
			args = append(args, fmt.Sprintf("K%d", opmask))
			c.addOpmask(opmask, op.Action)
			opmask++
		default:
			switch {
			case strings.HasPrefix(t, "imm"):
				args = append(args, "$1")
			case slices.Contains([]string{"m8", "m16", "m32", "m64", "m128", "m256", "m512"}, t):
				args = append(args, "(R13)")
				c.mem = true
				c.addGP("R13", "r64", inst.R)
			default:
				return nil, false
			}
		}
	}
	for _, op := range f.ImplicitOperands {
		if !c.addImplicit(op.Register, op.Action) {
			return nil, false
		}
	}
	if strings.HasPrefix(opcode, "V") {
		// These clear the rest of a vector register they write, which avo takes into
		// account separately (see pass.ZeroExtendVectorOutputs).
		for i := cpuVec; i < len(c.out); i += 8 {
			if c.out[i] != 0 {
				for j := range 8 {
					c.out[i+j] = 1<<64 - 1
				}
			}
		}
	}
	c.args = strings.Join(args, ", ")
	return c, true
}

// addGP adds a general-purpose register operand of type r8, r16, r32 or r64.
func (c *cpuForm) addGP(name, typ string, a inst.Action) {
	r := slices.Index(cpuGP, name)
	mask := map[string]uint64{"r8": 0xff, "r16": 0xffff, "r32": 0xffffffff, "r64": 1<<64 - 1}[typ]
	if a.Read() {
		c.in[r] |= mask
	}
	if a.Write() {
		if typ == "r32" {
			mask = 1<<64 - 1 // clears the upper half
			if a.Read() {
				// CMPXCHGL and CMOV may leave all of it alone. This is safe: no
				// other register can be given the upper half while the lower half
				// is in use.
				c.in[r] = mask
			}
		}
		c.out[r] |= mask
	}
}

func (c *cpuForm) addVec(r int, typ string, a inst.Action) {
	for j := range map[string]int{"xmm": 2, "ymm": 4, "zmm": 8}[typ] {
		if a.Read() {
			c.in[cpuVec+8*r+j] = 1<<64 - 1
		}
		if a.Write() {
			c.out[cpuVec+8*r+j] = 1<<64 - 1
		}
	}
}

func (c *cpuForm) addOpmask(r int, a inst.Action) {
	if a.Read() {
		c.in[cpuOpmask+r] = 1<<64 - 1
	}
	if a.Write() {
		c.out[cpuOpmask+r] = 1<<64 - 1
	}
}

// addImplicit adds a register by its Intel name. It reports whether the test
// knows it.
func (c *cpuForm) addImplicit(name string, a inst.Action) bool {
	if name == "xmm0" {
		c.addVec(0, "xmm", a)
		return true
	}
	switch {
	case slices.Contains([]string{"al", "cl", "dl", "bl"}, name):
		c.addGP(strings.ToUpper(name[:1])+"X", "r8", a)
	case slices.Contains([]string{"ax", "cx", "dx", "bx"}, name):
		c.addGP(strings.ToUpper(name), "r16", a)
	case slices.Contains([]string{"eax", "ecx", "edx", "ebx"}, name):
		c.addGP(strings.ToUpper(name[1:]), "r32", a)
	case slices.Contains([]string{"rax", "rcx", "rdx", "rbx"}, name):
		c.addGP(strings.ToUpper(name[1:]), "r64", a)
	default:
		return false
	}
	return true
}

// function writes a function that loads all registers from a state, executes the
// instruction, and stores all registers to another state.
func (c *cpuForm) function(w *bytes.Buffer, name, opcode string) {
	fmt.Fprintf(w, "\nTEXT ·%s(SB), NOSPLIT, $16-16\n", name)
	for _, i := range []string{
		"XORL AX, AX", // sets the flags
		"MOVQ in+0(FP), AX",
		"CALL load<>(SB)",
		opcode + " " + c.args,
		"MOVQ AX, 0(SP)",
		"MOVQ out+8(FP), AX",
		"CALL store<>(SB)",
		"MOVQ 0(SP), CX",
		"MOVQ CX, 0(AX)",
		"VZEROUPPER",
		"RET",
	} {
		fmt.Fprintf(w, "\t%s\n", i)
	}
}

// loadAndStore writes functions that load all registers from the state at AX, and
// store all but AX to it.
func loadAndStore(w *bytes.Buffer) {
	var load, store []string
	add := func(mov, r string, i int) {
		load = append(load, fmt.Sprintf("%s %d(AX), %s", mov, 8*i, r))
		if r != "AX" {
			store = append(store, fmt.Sprintf("%s %s, %d(AX)", mov, r, 8*i))
		}
	}
	for r := range 16 {
		if cpu.X86.HasAVX512 {
			add("VMOVDQU64", fmt.Sprintf("Z%d", r), cpuVec+8*r)
		} else {
			add("VMOVDQU", fmt.Sprintf("Y%d", r), cpuVec+8*r)
		}
	}
	if cpu.X86.HasAVX512 {
		for r := range 8 {
			add("KMOVQ", fmt.Sprintf("K%d", r), cpuOpmask+r)
		}
	}
	for r, name := range slices.Backward(cpuGP) { // AX last
		add("MOVQ", name, r)
	}
	for name, instructions := range map[string][]string{"load": load, "store": store} {
		fmt.Fprintf(w, "\nTEXT %s<>(SB), NOSPLIT|NOFRAME, $0\n\t%s\n\tRET\n", name, strings.Join(instructions, "\n\t"))
	}
}
