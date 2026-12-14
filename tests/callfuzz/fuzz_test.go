package callfuzz

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/honeycombio/avo/internal/test"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
)

var (
	seed        = flag.Int64("seed", 1, "seed of the first program")
	numPrograms = flag.Int("programs", 500, "number of programs")
	emulator    = flag.String("arm64exec", "qemu-aarch64", "command that runs an arm64 executable, given as its argument")
)

// TestPrograms checks that random programs pass the right values. For arm64, it needs
// either such a machine or something to run the executable with. To run others:
//
//	go test ./tests/callfuzz -programs 10000 -seed 1000
func TestPrograms(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires linux")
	}
	programs := map[int64]*program{}
	sections := map[int64][]ir.Section{}
	for i := range int64(*numPrograms) {
		s := *seed + i
		programs[s] = newProgram(s)
		f, err := programs[s].Result()
		if err != nil {
			t.Fatalf("seed %d: %v", s, err)
		}
		if err := pass.Compile.Execute(f); err != nil {
			t.Fatalf("seed %d: %v", s, err)
		}
		sections[s] = f.Sections
	}
	cfg := printer.Config{Name: "callfuzz"}
	for _, arch := range []struct {
		name    string
		printer printer.Printer
	}{
		{"amd64", printer.NewGoAsm(cfg)},
		{"arm64", printer.NewARM64Asm(cfg)},
	} {
		t.Run(arch.name, func(t *testing.T) {
			var command []string
			if arch.name != runtime.GOARCH {
				if arch.name != "arm64" {
					t.Skip("requires " + arch.name)
				}
				if _, err := exec.LookPath(*emulator); err != nil {
					t.Skipf("cannot run arm64 executables: %v", err)
				}
				command = append(command, *emulator)
			}
			command = append(command, buildPrograms(t, arch.name, arch.printer, programs, sections))
			for i, f := range failures(t, test.RunProgram(t, command...)) {
				if i >= 3 {
					t.Errorf("seed %d fails too", f.seed)
					continue
				}
				t.Errorf("seed %d: %s\n%s", f.seed, f.difference, assembly(t, arch.printer, sections[f.seed]))
			}
		})
	}
}

// failure is a program that passes a wrong value.
type failure struct {
	seed       int64
	difference string
}

// failures parses the output of testdata/main.go.
func failures(t *testing.T, lines []string) []failure {
	t.Helper()
	last := len(lines) - 1
	if lines[last] != "done" {
		t.Fatalf("unexpected output: %q", lines[last])
	}
	var fs []failure
	for _, line := range lines[:last] {
		n, difference, _ := strings.Cut(line, " ")
		s, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		fs = append(fs, failure{s, difference})
	}
	return fs
}

// buildPrograms returns an executable that runs the programs (see testdata/main.go).
func buildPrograms(t *testing.T, arch string, p printer.Printer, programs map[int64]*program, sections map[int64][]ir.Section) string {
	t.Helper()
	main, err := os.ReadFile("testdata/main.go")
	if err != nil {
		t.Fatal(err)
	}
	var all []ir.Section
	var stubs, table bytes.Buffer
	for i := range int64(len(programs)) {
		s := *seed + i
		all = append(all, sections[s]...)
		fmt.Fprintf(&stubs, "//go:noescape\nfunc %s(st *state)\n\n", programs[s].name)
		fmt.Fprintf(&table, "\t{%d, %s, %#v},\n", s, programs[s].name, programs[s].want)
	}
	return test.BuildProgram(t, map[string][]byte{
		"main.go":                 main,
		"programs.go":             fmt.Appendf(nil, "package main\n\n%svar programs = []program{\n%s}\n", &stubs, &table),
		"programs_" + arch + ".s": assembly(t, p, all),
	}, "GOOS=linux", "GOARCH="+arch)
}

// assembly returns the assembly of functions.
func assembly(t *testing.T, p printer.Printer, sections []ir.Section) []byte {
	t.Helper()
	f := ir.NewFile()
	f.Includes = []string{"textflag.h", "funcdata.h"}
	f.Sections = sections
	b, err := p.Print(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
