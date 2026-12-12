package ir

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// NativeOpcode is the Opcode of every instruction that has Native set. It is
// no real opcode, so that passes which match opcodes leave these alone.
const NativeOpcode = "NATIVE"

// Native is an instruction written as Go assembly for one architecture.
type Native struct {
	Arch string // GOARCH
	// Text is one instruction, or several separated by semicolons, in which %0,
	// %1 and so on stand for the instruction's operands.
	Text string
}

var (
	placeholder = regexp.MustCompile(`%(F?)([0-9]+)`)
	mnemonic    = regexp.MustCompile(`^[A-Z][A-Z0-9_.]*$`)

	// Registers and control flow that the register allocator would not see.
	nativeRegister = map[string]*regexp.Regexp{
		"amd64": regexp.MustCompile(`\b([ABCD][XLH]|[SD]IB?|[SB]PB?|R[0-9]+[BWL]?|[XYZMK][0-9]+|FP|PC)\b`),
		"arm64": regexp.MustCompile(`\b([RFV][0-9]+|R[0-9]+_[A-Z]+|RSP|SP|FP|LR|PC|g)\b`),
	}
	nativeBranch = map[string]*regexp.Regexp{
		"amd64": regexp.MustCompile(`^(J[A-Z]+|CALL|RET|LOOP[A-Z]*|SYSCALL)$`),
		"arm64": regexp.MustCompile(`^(B|BL|BR|BLR|B(EQ|NE|CS|HS|CC|LO|MI|PL|VS|VC|HI|LS|GE|LT|GT|LE)|CBN?ZW?|TBN?Z|JMP|CALL|RET|ERET|SVC)$`),
	}
)

// NewNative builds an instruction written as text for arch, which reads and
// writes the given registers. They become its operands, reads first.
func NewNative(arch, text string, reads, writes []operand.Op) (*Instruction, error) {
	i := &Instruction{
		Opcode:   NativeOpcode,
		Operands: slices.Concat(reads, writes),
		Inputs:   slices.Clone(reads),
		Outputs:  slices.Clone(writes),
		Native:   &Native{Arch: arch, Text: text},
	}
	if err := i.Native.check(i.Operands, writes); err != nil {
		return nil, fmt.Errorf("%s instruction %q: %w", arch, text, err)
	}
	return i, nil
}

func (n *Native) check(ops, writes []operand.Op) error {
	for _, op := range ops {
		if err := n.checkRegister(op); err != nil {
			return err
		}
	}
	for _, r := range operandRegisters(writes) {
		if n.Arch == "arm64" && r.Size() < 4 {
			// amd64 keeps the rest of the register, and liveness relies on it.
			return fmt.Errorf("arm64 writes whole registers, not %d bytes", r.Size())
		}
	}
	if err := n.checkStatements(); err != nil {
		return err
	}
	return n.checkPlaceholders(operandRegisters(ops))
}

// operandRegisters returns the operands that are registers.
func operandRegisters(ops []operand.Op) []reg.Register {
	var rs []reg.Register
	for _, op := range ops {
		if r, ok := op.(reg.Register); ok {
			rs = append(rs, r)
		}
	}
	return rs
}

// checkRegister reports whether op is a register that n can use.
func (n *Native) checkRegister(op operand.Op) error {
	r, ok := op.(reg.Register)
	if !ok {
		return fmt.Errorf("operand %v is not a register", op)
	}
	k := r.Kind()
	if k != reg.KindGP && k != reg.KindVector && k != reg.KindOpmask || r.Asm() == "SP" {
		return fmt.Errorf("cannot use %s as an operand", r.Asm())
	}
	if n.Arch != "arm64" {
		return nil
	}
	if k == reg.KindOpmask || r.Mask() == reg.S8H.Mask() {
		return fmt.Errorf("arm64 has no equivalent of register %s", r.Asm())
	}
	if k == reg.KindVector && r.Size() > 16 {
		return fmt.Errorf("arm64 vector registers have 16 bytes, not the %d of %s", r.Size(), r.Asm())
	}
	return nil
}

// checkStatements checks that the text is only instructions that do not branch.
func (n *Native) checkStatements() error {
	if strings.ContainsAny(n.Text, "\n\r") {
		return errors.New("must be a single line")
	}
	if strings.Contains(n.Text, "//") || strings.Contains(n.Text, "/*") {
		return errors.New("must not contain a comment")
	}
	for _, s := range n.statements() {
		op, _, _ := strings.Cut(s, " ")
		if !mnemonic.MatchString(op) {
			return fmt.Errorf("%q is not an instruction name", op)
		}
		if base, _, _ := strings.Cut(op, "."); nativeBranch[n.Arch].MatchString(base) {
			return fmt.Errorf("%s would hide control flow from the register allocator", op)
		}
	}
	return nil
}

// checkPlaceholders checks that the text names registers only as operands.
func (n *Native) checkPlaceholders(ops []reg.Register) error {
	var used []reg.Register
	for _, m := range placeholder.FindAllStringSubmatch(n.Text, -1) {
		idx := index(m[2])
		if idx >= len(ops) {
			return fmt.Errorf("%s has no operand: there are %d", m[0], len(ops))
		}
		if m[1] != "" && (n.Arch != "arm64" || ops[idx].Kind() != reg.KindVector) {
			return fmt.Errorf("%s is only for arm64 vector registers", m[0])
		}
		used = append(used, ops[idx])
	}
	rest := placeholder.ReplaceAllString(n.Text, "")
	if strings.Contains(rest, "%") {
		return errors.New("% must be followed by an operand number")
	}
	if r := nativeRegister[n.Arch].FindString(rest); r != "" {
		return fmt.Errorf("names register %s; pass it as an operand", r)
	}

	// An amd64 instruction may use a fixed register without naming it. On
	// arm64 that cannot work, since the printer picks the register's name.
	for idx, r := range ops {
		if n.Arch == "arm64" && !slices.Contains(used, r) {
			return fmt.Errorf("operand %%%d is not used", idx)
		}
	}
	return nil
}

// index parses the number of an operand. Absurd ones stay out of range.
func index(digits string) int {
	n := 0
	for _, d := range digits {
		n = min(n*10+int(d-'0'), 1<<20)
	}
	return n
}

func (n *Native) statements() []string {
	parts := strings.Split(n.Text, ";")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// Format returns the instructions, as opcodes and operands, with ops filled in, for a printer of
// assembly for arch. name returns a register's name; view is 'F' if its F
// name is wanted, and otherwise 0.
func (n *Native) Format(arch string, ops []operand.Op, name func(r reg.Register, view byte) string) ([][2]string, error) {
	if arch != n.Arch {
		return nil, fmt.Errorf("%s instruction %q in %s output: generate one architecture per run and test Target", n.Arch, n.Text, arch)
	}
	rs := operandRegisters(ops)
	var lines [][2]string
	for _, s := range n.statements() {
		s = placeholder.ReplaceAllStringFunc(s, func(p string) string {
			m := placeholder.FindStringSubmatch(p)
			var view byte
			if m[1] != "" {
				view = m[1][0]
			}
			return name(rs[index(m[2])], view)
		})
		op, operands, _ := strings.Cut(s, " ")
		lines = append(lines, [2]string{op, strings.TrimSpace(operands)})
	}
	return lines, nil
}
