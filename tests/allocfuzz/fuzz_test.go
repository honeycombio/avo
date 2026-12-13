package allocfuzz

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/honeycombio/avo/internal/test"
	"github.com/honeycombio/avo/ir"
	"github.com/honeycombio/avo/pass"
	"github.com/honeycombio/avo/printer"
)

var (
	seed        = flag.Int64("seed", 1, "seed of the first program")
	numPrograms = flag.Int("programs", 3000, "number of programs")
)

// compiled is a program in both versions.
type compiled struct {
	seed            int64
	reference, test *ir.Function
}

// TestPrograms checks that random programs do the same with virtual registers as
// with physical ones. It only uses instructions that the CPU supports, and not
// AVX-512. By default, that is enough to feature each of them once. To run others:
//
//	go test ./tests/allocfuzz -programs 10000 -seed 5000
func TestPrograms(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires linux/amd64")
	}
	if !test.CPUSupports([]string{"AVX2", "BMI2"}) {
		t.Skip("requires AVX2 and BMI2")
	}

	programs := generate(t)
	lines := run(t, programs)
	if last := len(lines) - 1; lines[last] != "done" {
		t.Fatalf("unexpected output: %q", lines[last])
	}
	bySeed := map[int64]compiled{}
	for _, p := range programs {
		bySeed[p.seed] = p
	}
	for i, line := range lines[:len(lines)-1] {
		s, difference, _ := strings.Cut(line, " ")
		if i >= 3 {
			t.Errorf("seed %s fails too", s)
			continue
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		p := bySeed[n]
		t.Errorf("seed %d: %s\n%s\n%s", n, difference, assembly(t, p.test), assembly(t, p.reference))
	}
}

// generate returns the programs. Few should need more registers than there are.
func generate(t *testing.T) []compiled {
	t.Helper()
	fs := findForms()
	results := make([]compiled, *numPrograms)
	var wg sync.WaitGroup
	limit := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range results {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			s := *seed + int64(i)
			reference, err := newProgram(s, fs, false).Result()
			if err != nil {
				t.Errorf("seed %d: reference: %v", s, err)
				return
			}
			f, err := newProgram(s, fs, true).Result()
			if err != nil {
				t.Errorf("seed %d: %v", s, err)
				return
			}
			if err := pass.Compile.Execute(f); err != nil {
				if !strings.Contains(err.Error(), "failed to allocate registers") {
					t.Errorf("seed %d: %v", s, err)
				}
				return
			}
			results[i] = compiled{seed: s, reference: reference.Functions()[0], test: f.Functions()[0]}
		})
	}
	wg.Wait()

	var programs []compiled
	for _, r := range results {
		if r.test != nil {
			programs = append(programs, r)
		}
	}
	failed := len(results) - len(programs)
	t.Logf("%d programs of %d instruction forms; %d others need too many registers", len(programs), len(fs), failed)
	if failed > len(results)/10 {
		t.Errorf("too few programs could be compiled")
	}
	return programs
}

// assembly returns the assembly of functions.
func assembly(t *testing.T, fns ...*ir.Function) []byte {
	t.Helper()
	f := ir.NewFile()
	for _, fn := range fns {
		f.AddSection(fn)
	}
	b, err := printer.NewGoAsm(printer.Config{Name: "allocfuzz"}).Print(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// run builds and runs the programs, and returns the lines that testdata/main.go
// prints.
func run(t *testing.T, programs []compiled) []string {
	t.Helper()
	main, err := os.ReadFile("testdata/main.go")
	if err != nil {
		t.Fatal(err)
	}
	var fns []*ir.Function
	var stubs, table bytes.Buffer
	for _, p := range programs {
		fns = append(fns, p.reference, p.test)
		for _, fn := range []*ir.Function{p.reference, p.test} {
			fmt.Fprintf(&stubs, "//go:noescape\nfunc %s(st *state)\n\n", fn.Name)
		}
		fmt.Fprintf(&table, "\t{%d, %s, %s},\n", p.seed, p.reference.Name, p.test.Name)
	}
	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"go.mod":           []byte("module fuzz\n\ngo 1.23\n"),
		"main.go":          main,
		"programs.go":      fmt.Appendf(nil, "package main\n\n%svar programs = []program{\n%s}\n", &stubs, &table),
		"programs_amd64.s": assembly(t, fns...),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "fuzz")
	cmd := exec.Command(test.GoTool(), "build", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var stderr bytes.Buffer
	cmd = exec.Command(exe)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}
