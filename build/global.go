package build

import (
	"flag"
	"fmt"
	"os"

	"github.com/honeycombio/avo/attr"
	"github.com/honeycombio/avo/buildtags"
	"github.com/honeycombio/avo/gotypes"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// ctx provides a global build context.
var ctx = NewContext()

// TEXT starts building a new function called name, with attributes a, and sets its signature (see SignatureExpr).
func TEXT(name string, a attr.Attribute, signature string) {
	ctx.Function(name)
	ctx.Attributes(a)
	ctx.SignatureExpr(signature)
}

// GLOBL declares a new static global data section with the given attributes.
func GLOBL(name string, a attr.Attribute) operand.Mem {
	// TODO(mbm): should this be static?
	g := ctx.StaticGlobal(name)
	ctx.DataAttributes(a)
	return g
}

// DATA adds a data value to the active data section.
func DATA(offset int, v operand.Constant) {
	ctx.AddDatum(offset, v)
}

var flags = NewFlags(flag.CommandLine)

// Generate builds and compiles the avo file built with the global context. This
// should be the final line of any avo program. Configuration is determined from command-line flags.
func Generate() {
	if !flag.Parsed() {
		flag.Parse()
	}
	cfg := flags.Config()

	status := Main(cfg, ctx)

	// To record coverage of integration tests we wrap main() functions in a test
	// functions. In this case we need the main function to terminate, therefore we
	// only exit for failure status codes.
	if status != 0 {
		os.Exit(status)
	}
}

// Target returns the architecture being generated, "amd64" or "arm64", so that
// a generator can contain code for only one of them.
//
// Avo programs describe one architecture at a time. If -arch lists more than
// one, Target does not return, but runs the program again for each. So call it
// before doing anything that should not be repeated. It parses the command line,
// so declare any flags of your own first.
func Target() string {
	if !flag.Parsed() {
		flag.Parse()
	}
	archs, err := flags.targets()
	if err == nil && len(archs) == 1 {
		ctx.goarch = archs[0]
		return archs[0]
	}
	if err == nil {
		err = flags.runForEach(archs)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "avo:", err)
		os.Exit(1)
	}
	os.Exit(0)
	return ""
}

// AMD64 adds an instruction written as Go amd64 assembly, for those avo does
// not know. See ARM64 for the arguments, which may be of any size here. If the
// instruction uses registers without naming them, as CPUID does, list them too.
func AMD64(text string, reads, writes []operand.Op) { ctx.AMD64(text, reads, writes) }

// ARM64 adds an instruction written as Go arm64 assembly. In text, %0, %1 and
// so on stand for the registers in reads followed by those in writes:
//
//	ARM64("STP (%0, %0), 16(%1)", []Op{pattern, dst}, nil)
//
// %F0 is the F name of a vector register, as in FLDPQ. A register the
// instruction updates belongs in both lists, such as the base of MOVD.P or
// MOVD.W, or the destination of BFI. General-purpose registers must be 64-bit,
// since the text names all of the register; use As64, and extend narrower values
// first.
//
// The text may be several instructions separated by semicolons. No two different
// operands share a register, even if one is not needed afterwards; to write to a
// register that is read, list it in both. The allocator does not know which
// registers must be consecutive, as in the lists of VLD1 and VTBL or the pairs of
// CASPD, so use physical registers for those. Generation fails if they are not.
//
// The text must not name registers itself, branch or move the stack pointer.
// Nor may it encode an instruction that uses registers, as with WORD.
// Flags do not carry across it in either direction: text that reads them must
// set them first, as in "CMP $8, %0; CSEL LO, %0, %1, %2", or generation fails.
// Generating any other architecture from a program that reaches this is an
// error; test Target first.
func ARM64(text string, reads, writes []operand.Op) { ctx.ARM64(text, reads, writes) }

// Package sets the package the generated file will belong to. Required to be able to reference types in the package.
// It sees the declarations for amd64, whichever architecture the generator runs on, or after a call of Target those
// for the architecture it returned.
func Package(path string) { ctx.Package(path) }

// Constraints sets build constraints for the file.
func Constraints(t buildtags.ConstraintsConvertable) { ctx.Constraints(t) }

// Constraint appends a constraint to the file's build constraints.
func Constraint(t buildtags.ConstraintConvertable) { ctx.Constraint(t) }

// ConstraintExpr appends a constraint to the file's build constraints. The
// constraint to add is parsed from the given expression. The expression should
// look the same as the content following "// +build " in regular build
// constraint comments.
func ConstraintExpr(expr string) { ctx.ConstraintExpr(expr) }

// GP8L allocates and returns a general-purpose 8-bit register (low byte).
func GP8L() reg.GPVirtual { return ctx.GP8L() }

// GP8H allocates and returns a general-purpose 8-bit register (high byte).
func GP8H() reg.GPVirtual { return ctx.GP8H() }

// GP8 allocates and returns a general-purpose 8-bit register (low byte).
func GP8() reg.GPVirtual { return ctx.GP8() }

// GP16 allocates and returns a general-purpose 16-bit register.
func GP16() reg.GPVirtual { return ctx.GP16() }

// GP32 allocates and returns a general-purpose 32-bit register.
func GP32() reg.GPVirtual { return ctx.GP32() }

// GP64 allocates and returns a general-purpose 64-bit register.
func GP64() reg.GPVirtual { return ctx.GP64() }

// XMM allocates and returns a 128-bit vector register.
func XMM() reg.VecVirtual { return ctx.XMM() }

// YMM allocates and returns a 256-bit vector register.
func YMM() reg.VecVirtual { return ctx.YMM() }

// ZMM allocates and returns a 512-bit vector register.
func ZMM() reg.VecVirtual { return ctx.ZMM() }

// K allocates and returns an opmask register.
func K() reg.OpmaskVirtual { return ctx.K() }

// Param returns a the named argument of the active function.
func Param(name string) gotypes.Component { return ctx.Param(name) }

// ParamIndex returns the ith argument of the active function.
func ParamIndex(i int) gotypes.Component { return ctx.ParamIndex(i) }

// Return returns a the named return value of the active function.
func Return(name string) gotypes.Component { return ctx.Return(name) }

// ReturnIndex returns the ith argument of the active function.
func ReturnIndex(i int) gotypes.Component { return ctx.ReturnIndex(i) }

// Load the function argument src into register dst. Returns the destination
// register. This is syntactic sugar: it will attempt to select the right MOV
// instruction based on the types involved.
func Load(src gotypes.Component, dst reg.Register) reg.Register { return ctx.Load(src, dst) }

// Store register src into return value dst. This is syntactic sugar: it will
// attempt to select the right MOV instruction based on the types involved.
func Store(src reg.Register, dst gotypes.Component) { ctx.Store(src, dst) }

// Dereference loads a pointer and returns its element type.
func Dereference(ptr gotypes.Component) gotypes.Component { return ctx.Dereference(ptr) }

// Function starts building a new function with the given name.
func Function(name string) { ctx.Function(name) }

// InternalFunction starts building a function without a Go declaration, which
// only assembly in the same file can use. For a name f, its symbol is f<>(SB):
//
//	CALL(LabelRef("f<>(SB)"))
//
// It cannot have a signature. Arguments and results may be in physical registers
// other than BP. avo keeps virtual registers out of those that the function uses,
// or that a caller has set, but may give them any other. So unless an internal
// function has no virtual registers, its callers should expect it to overwrite
// all. For arm64, results have to be in memory.
func InternalFunction(name string) { ctx.InternalFunction(name) }

// Doc adds documentation comment lines to the currently active function.
func Doc(lines ...string) { ctx.Doc(lines...) }

// Pragma adds a compiler directive to the currently active function.
func Pragma(directive string, args ...string) { ctx.Pragma(directive, args...) }

// Attributes sets function attributes for the currently active function.
func Attributes(a attr.Attribute) { ctx.Attributes(a) }

// SignatureExpr parses the signature expression and sets it as the active function's signature.
func SignatureExpr(expr string) { ctx.SignatureExpr(expr) }

// Implement starts building a function of the given name, whose type is
// specified by a stub in the containing package.
func Implement(name string) { ctx.Implement(name) }

// AllocLocal allocates size bytes in the stack of the currently active function.
// Returns a reference to the base pointer for the newly allocated region.
func AllocLocal(size int) operand.Mem { return ctx.AllocLocal(size) }

// NoLocalPointers declares that the memory from AllocLocal in the currently
// active function holds no pointers that the runtime has to know about, like
// NO_LOCAL_POINTERS in Go assembly.
//
// A function that has such memory and uses CALL needs it. Otherwise the program
// crashes with "missing stackmap" if the stack grows or the garbage collector
// runs during the call. That can happen even if what is called is assembly
// marked NOSPLIT: it may call something else, or panic because of a nil pointer.
// So it is an error to leave it out, except if all that is called is NOSPLIT
// functions of the same program that call nothing. A panic in one of those can
// still crash the program, so declare it there too if it is true.
//
// It is a promise that only the author can make. During the call, the garbage
// collector does not see a pointer in that memory, so something else has to keep
// what it points to alive, such as an argument of the function. And if the stack
// moves, a pointer into it is not updated. So load pointers from the arguments
// again after the call. The arguments of a Go function that is called are no
// problem: the runtime knows from its declaration which are pointers.
//
// Store results that are pointers after the last CALL. The garbage collector
// does not see those either until the function returns.
func NoLocalPointers() { ctx.NoLocalPointers() }

// NoRegisterArguments declares that the functions that the currently active one
// calls or jumps to take no arguments in registers. That is so for Go functions,
// and for those like runtime·memmove that Go code can call: they follow ABI0, with
// all arguments on the stack.
//
// Without it, avo takes any physical register that was written before a CALL to be
// an argument, and keeps virtual registers out of it up to the call. That can leave
// too few of them, even if it was written for another purpose.
//
// It is a promise that only the author can make. If it is false, a virtual register
// may overwrite an argument. It is an error if avo can tell, because a function of
// the same file reads a register that it has not written to.
func NoRegisterArguments() { ctx.NoRegisterArguments() }

// Label adds a label to the active function.
func Label(name string) { ctx.Label(name) }

// Comment adds comment lines to the active function.
func Comment(lines ...string) { ctx.Comment(lines...) }

// Commentf adds a formtted comment line.
func Commentf(format string, a ...any) { ctx.Commentf(format, a...) }

// ConstData builds a static data section containing just the given constant.
func ConstData(name string, v operand.Constant) operand.Mem { return ctx.ConstData(name, v) }

// Instruction adds an instruction to the active function.
func Instruction(i *ir.Instruction) { ctx.Instruction(i) }
