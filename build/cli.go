package build

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"

	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
)

// Config contains options for an avo main function.
type Config struct {
	ErrOut     io.Writer
	MaxErrors  int // max errors to report; 0 means unlimited
	CPUProfile io.WriteCloser
	Passes     []pass.Interface
}

// Main is the standard main function for an avo program. This extracts the
// result from the build Context (logging and exiting on error), and performs
// configured passes.
func Main(cfg *Config, context *Context) int {
	diag := log.New(cfg.ErrOut, "", 0)

	if cfg.CPUProfile != nil {
		defer cfg.CPUProfile.Close()
		if err := pprof.StartCPUProfile(cfg.CPUProfile); err != nil {
			diag.Println("could not start CPU profile: ", err)
			return 1
		}
		defer pprof.StopCPUProfile()
	}

	f, err := context.Result()
	if err != nil {
		LogError(diag, err, cfg.MaxErrors)
		return 1
	}

	p := pass.Concat(cfg.Passes...)
	if err := p.Execute(f); err != nil {
		diag.Println(err)
		return 1
	}

	return 0
}

// Flags represents CLI flags for an avo program.
type Flags struct {
	errout         *outputValue
	allerrors      bool
	cpuprof        *outputValue
	pkg            string
	arch           string
	only           string // the one of the architectures in arch to generate, if set
	stubsFile      string // where to write stubs instead of stdout, if set
	arm64BMI2      bool
	arm64PromoSlot bool
	arm64VecPair   bool
	goasm          *printerValue
	arm64          *printerValue
	stubs          *printerValue
	printers       []*printerValue
}

// archPrinter maps a GOARCH to the printer that produces its assembly. amd64 is
// emitted by the standard goasm printer; arm64 by the EXPERIMENTAL lowering
// printer (which lowers the amd64 instruction stream).
var archPrinter = map[string]printer.Builder{
	"amd64": printer.NewGoAsm,
	"arm64": printer.NewARM64Asm,
}

// NewFlags initializes avo flags for the given FlagSet.
func NewFlags(fs *flag.FlagSet) *Flags {
	f := &Flags{only: os.Getenv(onlyArchEnv)}
	f.stubsFile = os.Getenv(stubsFileEnv)
	for _, env := range []string{onlyArchEnv, stubsFileEnv} {
		_ = os.Unsetenv(env) // it is not for other programs that this one may run
	}

	f.errout = newOutputValue(os.Stderr)
	fs.Var(f.errout, "log", "diagnostics output")

	fs.BoolVar(&f.allerrors, "e", false, "no limit on number of errors reported")

	f.cpuprof = newOutputValue(nil)
	fs.Var(f.cpuprof, "cpuprofile", "write cpu profile to `file`")

	fs.StringVar(&f.pkg, "pkg", "", "package name (defaults to current directory name)")

	fs.StringVar(&f.arch, "arch", "", "comma-separated list of GOARCH values to emit; treats -out as a base path and writes <base>_GOARCH.s for each (amd64 via goasm, arm64 via the EXPERIMENTAL lowering printer)")

	fs.BoolVar(&f.arm64BMI2, "arm64-prefer-bmi2", false, "EXPERIMENTAL arm64 lowering: prefer a function's BMI2 twin over its generic one when both exist (default prefers generic; BMI2 x86 code is tuned for x86 and is not reliably faster once lowered -- measure before enabling)")
	fs.BoolVar(&f.arm64PromoSlot, "arm64-promote-stack-slots", false, "EXPERIMENTAL arm64 lowering: keep whole-8-byte frame slots in spare arm64 registers instead of the stack, folding away most of their loads and stores (measure)")
	fs.BoolVar(&f.arm64VecPair, "arm64-pair-vector-moves", false, "EXPERIMENTAL arm64 lowering: pair adjacent 16-byte vector loads or stores into FLDPQ/FSTPQ (measure)")

	f.goasm = newLazyPrinterValue(printer.NewGoAsm, stdout)
	fs.Var(f.goasm, "out", "assembly output (or, with -arch, the base path)")

	f.arm64 = newLazyPrinterValue(printer.NewARM64Asm, nil)
	fs.Var(f.arm64, "arm64", "EXPERIMENTAL arm64 assembly output (lowered from amd64); prefer -arch")

	f.stubs = newLazyPrinterValue(printer.NewStubs, nil)
	fs.Var(f.stubs, "stubs", "go stub file")

	f.printers = []*printerValue{f.goasm, f.arm64, f.stubs}

	return f
}

// Config builds a configuration object based on flag values.
func (f *Flags) Config() *Config {
	pc := printer.NewGoRunConfig()
	if f.pkg != "" {
		pc.Pkg = f.pkg
	}
	pc.ARM64PreferBMI2 = f.arm64BMI2
	pc.ARM64PromoteStackSlots = f.arm64PromoSlot
	pc.ARM64PairVectorMoves = f.arm64VecPair

	passes, err := f.passes(pc)
	if err != nil {
		passes = []pass.Interface{pass.Func(func(*ir.File) error { return err })}
	}

	cfg := &Config{
		ErrOut:     f.errout.w,
		MaxErrors:  10,
		CPUProfile: f.cpuprof.w,
		Passes:     passes,
	}

	if f.allerrors {
		cfg.MaxErrors = 0
	}

	return cfg
}

// targets returns the architectures the flags ask for.
func (f *Flags) targets() ([]string, error) {
	if f.arch == "" {
		if f.arm64.filename == "" {
			return []string{"amd64"}, nil
		}
		return nil, errors.New("Target needs -arch rather than -arm64")
	}
	var archs []string
	for _, arch := range strings.Split(f.arch, ",") {
		arch = strings.TrimSpace(arch)
		if arch == "" || slices.Contains(archs, arch) {
			continue
		}
		if _, ok := archPrinter[arch]; !ok {
			return nil, fmt.Errorf("-arch %q not supported (have amd64, arm64)", arch)
		}
		archs = append(archs, arch)
	}
	switch {
	case len(archs) == 0:
		return nil, fmt.Errorf("no architecture in -arch %q", f.arch)
	case f.arm64.filename != "":
		return nil, errors.New("-arch and -arm64 cannot be used together")
	case len(archs) > 1 && toStdout(f.goasm.filename):
		return nil, fmt.Errorf("-arch %s needs a file name for -out, from which it makes one for each", f.arch)
	case slices.Contains(archs, f.only):
		return []string{f.only}, nil
	}
	return archs, nil
}

// toStdout reports whether the output for a filename goes to stdout.
func toStdout(filename string) bool { return filename == "" || filename == "-" }

// onlyArchEnv is the environment variable with which runForEach has the program
// generate one of the architectures in -arch.
const onlyArchEnv = "AVO_ONLY_ARCH"

// stubsFileEnv is the environment variable with which runForEach has the program
// write stubs to a file rather than stdout.
const stubsFileEnv = "AVO_STUBS_FILE"

// runForEach runs this program again for each architecture, with the same
// arguments. Both runs write the same stubs, so those have to be equal.
func (f *Flags) runForEach(archs []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	env, stubsFile := os.Environ(), f.stubs.filename
	if stubsFile == "-" {
		dir, err := os.MkdirTemp("", "avo")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		stubsFile = filepath.Join(dir, "stubs.go")
		env = append(env, stubsFileEnv+"="+stubsFile)
	}
	var stubs []byte
	for n, arch := range archs {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Env = append(slices.Clone(env), onlyArchEnv+"="+arch)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("generating %s: %w", arch, err)
		}
		if stubsFile == "" {
			continue
		}
		b, err := os.ReadFile(stubsFile)
		if err != nil {
			return err
		}
		if n > 0 && !bytes.Equal(b, stubs) {
			return errStubsDiffer
		}
		stubs = b
	}
	if f.stubs.filename == "-" {
		_, err = os.Stdout.Write(stubs)
	}
	return err
}

// errStubsDiffer is the error for functions that are not the same on amd64 and
// arm64, and can therefore not be declared in one file.
var errStubsDiffer = errors.New("stubs for amd64 and arm64 differ: declare the same functions for both, " +
	"with names that do not end in _amd64 or _bmi2 as those change for arm64, or run the generator for each with its own -stubs")

// passes returns the passes that compile a file and write what the flags ask for.
func (f *Flags) passes(pc printer.Config) ([]pass.Interface, error) {
	passes := []pass.Interface{pass.Compile}
	archs := []string{"amd64"}
	if f.arch != "" {
		var err error
		if archs, err = f.targets(); err != nil {
			return nil, err
		}
	} else if f.arm64.filename != "" {
		archs = append(archs, "arm64")
	}

	if f.stubs.filename != "" {
		switch {
		case len(archs) > 1:
			passes = append(passes, pass.Func(func(file *ir.File) error { return checkStubs(pc, file) }))
		case archs[0] == "arm64":
			f.stubs.Builder = printer.NewARM64Stubs
		}
		if f.stubsFile != "" && f.stubs.filename == "-" {
			f.stubs.filename = f.stubsFile
		}
	}

	printers := f.printers
	if f.arch != "" {
		for _, arch := range archs {
			// The base x.s becomes x_arm64.s.
			out := newLazyPrinterValue(archPrinter[arch], stdout)
			if !toStdout(f.goasm.filename) {
				out.filename = archFilename(f.goasm.filename, arch)
			}
			passes = append(passes, out.Build(pc))
		}
		printers = []*printerValue{f.stubs}
	}
	for _, pv := range printers {
		if p := pv.Build(pc); p != nil {
			passes = append(passes, p)
		}
	}
	return passes, nil
}

// checkStubs checks that one file can declare the functions for both
// architectures.
func checkStubs(pc printer.Config, file *ir.File) error {
	amd64, err := printer.NewStubs(pc).Print(file)
	if err != nil {
		return err
	}
	arm64, err := printer.NewARM64Stubs(pc).Print(file)
	if err != nil {
		return err
	}
	if !bytes.Equal(amd64, arm64) {
		return errStubsDiffer
	}
	return nil
}

// archFilename inserts _GOARCH before the extension of base.
func archFilename(base, arch string) string {
	ext := filepath.Ext(base)
	return base[:len(base)-len(ext)] + "_" + arch + ext
}

type outputValue struct {
	w        io.WriteCloser
	filename string
	lazy     bool // defer file creation to Build (so the path can be reused, e.g. as an -arch base)
}

func newOutputValue(dflt io.WriteCloser) *outputValue {
	return &outputValue{w: dflt}
}

func (o *outputValue) String() string {
	if o == nil {
		return ""
	}
	return o.filename
}

func (o *outputValue) Set(s string) error {
	o.filename = s
	if o.lazy && s != "-" {
		return nil // created later in Build / archPasses
	}
	w, err := createOutput(s)
	if err != nil {
		return err
	}
	o.w = w
	return nil
}

// createOutput opens a writer for the given filename ("-" means stdout).
func createOutput(filename string) (io.WriteCloser, error) {
	if filename == "-" {
		return stdout, nil
	}
	return os.Create(filename)
}

type printerValue struct {
	*outputValue
	Builder printer.Builder
}

func newPrinterValue(b printer.Builder, dflt io.WriteCloser) *printerValue {
	return &printerValue{
		outputValue: newOutputValue(dflt),
		Builder:     b,
	}
}

// newLazyPrinterValue is like newPrinterValue but defers file creation until
// Build, so the filename can also serve as a base path for -arch.
func newLazyPrinterValue(b printer.Builder, dflt io.WriteCloser) *printerValue {
	pv := newPrinterValue(b, dflt)
	pv.lazy = true
	return pv
}

func (p *printerValue) Build(cfg printer.Config) pass.Interface {
	// Materialize a deferred -out filename. A lazy printer leaves its writer as
	// the default (goasm defaults to stdout) during Set so the path can double as
	// an -arch base; an explicit -out must still win over that default, so the
	// file is opened here rather than falling back to the (non-nil) default.
	if p.lazy && p.filename != "" && p.filename != "-" {
		w, err := createOutput(p.filename)
		if err != nil {
			panic(err)
		}
		p.outputValue.w = w
		p.lazy = false // materialized; a second Build must not reopen it
	} else if p.outputValue.w == nil && p.outputValue.filename != "" {
		w, err := createOutput(p.outputValue.filename)
		if err != nil {
			panic(err)
		}
		p.outputValue.w = w
	}
	if p.outputValue.w == nil {
		return nil
	}
	return &pass.Output{
		Writer:  p.outputValue.w,
		Printer: p.Builder(cfg),
	}
}

// stdout is not closed, as more than one output can go there.
var stdout = nopwritecloser{os.Stdout}

// nopwritecloser wraps a Writer and provides a null implementation of Close().
type nopwritecloser struct {
	io.Writer
}

func (nopwritecloser) Close() error { return nil }
