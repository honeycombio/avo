package pass

import (
	"fmt"
	"slices"
	"strings"

	"github.com/honeycombio/avo/internal/call"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// VerifyBasePointer rejects a CALL that a value written to the base pointer
// register may reach, if what it calls may be a Go function.
//
// On amd64, that register holds the frame pointer in Go code. The execution
// tracer and the block and mutex profilers follow it from one frame to the next,
// and crash the program if it is anything else. That the register is restored when
// the function returns does not help during the call.
//
// It has to be saved again after each CALL, as the stack may have moved. This does
// not detect an older value.
//
// Assembly does not need it, so calls of functions in this file are fine unless
// those in turn call others. Loading the register from the stack counts as
// restoring it. Virtual registers need no check: AllocateRegisters does not use
// the base pointer for them in a function with a CALL.
//
// It requires the control flow graph.
func VerifyBasePointer(f *ir.File) error {
	internal := callsWithinFile(f)
	for _, fn := range f.Functions() {
		if i := reachedWithoutFramePointer(fn, internal); i != nil {
			return fmt.Errorf("function %s: CALL %s: BP may not hold the frame pointer, which a Go function needs; save it to memory from AllocLocal before overwriting it, again after each CALL, and load it before the next",
				fn.Name, i.Operands[0].Asm())
		}
	}
	return nil
}

// reachedWithoutFramePointer returns a call to a function that is not in
// internal, which a value written to the base pointer register in fn may reach.
func reachedWithoutFramePointer(fn *ir.Function, internal map[functionName]bool) *ir.Instruction {
	var visit []*ir.Instruction
	for _, i := range fn.Instructions() {
		if writesBasePointer(i) && !restoresBasePointer(i) {
			visit = append(visit, i.Succ...)
		}
	}
	visited := map[*ir.Instruction]bool{}
	for len(visit) > 0 {
		i := visit[len(visit)-1]
		visit = visit[:len(visit)-1]
		if i == nil || visited[i] {
			continue
		}
		visited[i] = true
		if isCall(i) && !callee(internal, i) {
			return i
		}
		if !writesBasePointer(i) {
			visit = append(visit, i.Succ...)
		}
	}
	return nil
}

// callsWithinFile returns the names of the functions in f that call none outside
// of it, directly or through others.
func callsWithinFile(f *ir.File) map[functionName]bool {
	internal := map[functionName]bool{}
	for _, fn := range f.Functions() {
		internal[nameOf(fn)] = true
	}
	for changed := true; changed; {
		changed = false
		for _, fn := range f.Functions() {
			name := nameOf(fn)
			leaves := slices.ContainsFunc(fn.Instructions(), func(i *ir.Instruction) bool {
				return call.CallsOrJumps(i) && !callee(internal, i)
			})
			if leaves && internal[name] {
				delete(internal, name)
				changed = true
			}
		}
	}
	return internal
}

func isCall(i *ir.Instruction) bool { return i.Opcode == "CALL" }

// Package symbols ·f and ·f<ABI0> name the same function, but neither
// can refer to the file-local f<>. Keep that distinction at every call.
type functionName struct {
	name     string
	internal bool
	abi0     bool
}

func nameOf(fn *ir.Function) functionName {
	if name, ok := strings.CutSuffix(fn.Name, "<>"); ok {
		return functionName{name: name, internal: true}
	}
	if fn.IsInternal {
		return functionName{name: fn.Name, internal: true}
	}
	return packageName(fn.Name)
}

func packageName(s string) functionName {
	name, abi0 := strings.CutSuffix(s, "<ABI0>")
	return functionName{name: name, abi0: abi0}
}

// callee looks up the function a call or jump is to. Only a package
// reference (·g) makes the ABI0 selector optional. Some generators strip
// the package dot, so accept bare names too, but require an exact match.
func callee[T any](functions map[functionName]T, i *ir.Instruction) T {
	target := i.SymbolTarget()
	if name, _, ok := call.SplitTarget(target); ok {
		if !strings.HasPrefix(target, "·") {
			return functions[functionName{name: name, internal: true}]
		}
		if v, found := functions[functionName{name: name}]; found {
			return v
		}
		return functions[functionName{name: name, abi0: true}]
	}
	name := strings.TrimSuffix(strings.TrimSuffix(target, "(SB)"), "+0")
	if s, ok := strings.CutPrefix(name, "·"); ok {
		n, local := strings.CutSuffix(s, "<>")
		return functions[functionName{name: n, internal: local}]
	}
	if name == "" || strings.ContainsAny(name, "·+-") {
		var zero T
		return zero
	}
	return functions[packageName(name)]
}

func writesBasePointer(i *ir.Instruction) bool {
	for _, r := range i.OutputRegisters() {
		if p := reg.ToPhysical(r); p != nil && (p.Info()&reg.BasePointer) != 0 {
			return true
		}
	}
	return false
}

// restoresBasePointer reports whether i, which writes the base pointer register,
// loads all of it from the stack.
func restoresBasePointer(i *ir.Instruction) bool {
	switch i.Opcode {
	case "POPQ":
		return true
	case "MOVQ":
		m, ok := i.Operands[0].(operand.Mem)
		return ok && m.Index == nil && (m.Base == reg.StackPointer || m.Base == reg.RSP)
	}
	return false
}
