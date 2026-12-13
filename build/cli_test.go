package build

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/honeycombio/avo/internal/test"
	"github.com/honeycombio/avo/operand"
	"github.com/honeycombio/avo/reg"
)

// TestFailedRunKeepsFiles checks that nothing is written unless everything can
// be. An empty stub file would stop the next run from loading the package.
func TestFailedRunKeepsFiles(t *testing.T) {
	ok := func(ctx *Context) { ctx.RET() }
	cases := []struct {
		Name  string
		Arch  string
		Build func(ctx *Context)
		Error bool
	}{
		{"Success", "amd64", ok, false},
		{"SuccessBoth", "amd64,arm64", ok, false},
		{"BadOperands", "amd64", func(ctx *Context) { ctx.MOVB(reg.AX, reg.AX) }, true},
		{"UnknownLabel", "amd64", func(ctx *Context) { ctx.JMP(operand.LabelRef("nowhere")) }, true},
		{"InvalidStub", "amd64", func(ctx *Context) { ctx.Pragma("x\n]") }, true},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			dir := t.TempDir()
			const before = "before"
			files := []string{filepath.Join(dir, "stub.go")}
			for _, arch := range strings.Split(c.Arch, ",") {
				files = append(files, filepath.Join(dir, "x_"+arch+".s"))
			}
			for _, name := range files {
				if err := os.WriteFile(name, []byte(before), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			f := NewFlags(fs)
			args := []string{"-arch", c.Arch, "-out", filepath.Join(dir, "x.s"), "-stubs", files[0], "-log", filepath.Join(dir, "log")}
			if err := fs.Parse(args); err != nil {
				t.Fatal(err)
			}
			ctx := NewContext()
			ctx.Function("f")
			c.Build(ctx)
			if status := Main(f.Config(), ctx); (status != 0) != c.Error {
				t.Errorf("exit status %d; expect error: %v", status, c.Error)
			}
			for _, name := range files {
				b, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				if kept := string(b) == before; kept != c.Error || len(b) == 0 {
					t.Errorf("%s: %q", filepath.Base(name), b)
				}
			}
		})
	}
}

// TestUnwritableOutput checks that an output that cannot be created is reported.
func TestUnwritableOutput(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := NewFlags(fs)
	if err := fs.Parse([]string{"-out", filepath.Join(dir, "none", "x.s"), "-log", log}); err != nil {
		t.Fatal(err)
	}
	if status := Main(f.Config(), NewContext()); status == 0 {
		t.Error("no error")
	}
	if b, err := os.ReadFile(log); err != nil || !strings.Contains(string(b), "x.s") {
		t.Errorf("log %q, %v", b, err)
	}
}

// TestArchFilename covers the base-path derivation used by -arch.
func TestArchFilename(t *testing.T) {
	if got, want := archFilename("seqdec.s", "arm64"), "seqdec_arm64.s"; got != want {
		t.Errorf("archFilename = %q, want %q", got, want)
	}
	if got, want := archFilename("dir/x.s", "amd64"), "dir/x_amd64.s"; got != want {
		t.Errorf("archFilename = %q, want %q", got, want)
	}
}

func TestTargets(t *testing.T) {
	for _, c := range []struct {
		only string
		args []string
		want []string // nil for an error
	}{
		{"", nil, []string{"amd64"}},
		{"", []string{"-out", "x.s"}, []string{"amd64"}},
		{"", []string{"-arch", "amd64"}, []string{"amd64"}},
		{"", []string{"-arch", "arm64"}, []string{"arm64"}},
		{"", []string{"-arch", "arm64", "-out", "-"}, []string{"arm64"}},
		{"", []string{"-arch", "amd64, arm64,", "-out", "x.s"}, []string{"amd64", "arm64"}},
		{"", []string{"-arch", "amd64,arm64"}, nil},
		{"", []string{"-arch", "amd64,arm64", "-out", "-"}, nil},
		{"", []string{"-arch", "arm64,arm64"}, []string{"arm64"}},
		{"arm64", []string{"-arch", "amd64,arm64", "-out", "x.s"}, []string{"arm64"}},
		{"arm64", []string{"-arch", "amd64"}, []string{"amd64"}},
		{"", []string{"-arch", "riscv64"}, nil},
		{"", []string{"-arch", "amd64,riscv64"}, nil},
		{"", []string{"-arch", ","}, nil},
		{"", []string{"-arm64", "x.s"}, nil},
		{"", []string{"-arch", "arm64", "-arm64", "x.s"}, nil},
		{"", []string{"-out", "x.s", "-arm64", "y.s"}, nil},
	} {
		t.Setenv(onlyArchEnv, c.only)
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		f := NewFlags(fs)
		if err := fs.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		got, err := f.targets()
		if !slices.Equal(got, c.want) || (err == nil) != (c.want != nil) {
			t.Errorf("%q %v: targets = %q, %v; want %q", c.only, c.args, got, err, c.want)
		}
	}
}

// TestTargetRunsForEach runs a generator that calls Target with more than one
// architecture in -arch.
func TestTargetRunsForEach(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "generator")
	if out, err := exec.Command(test.GoTool(), "build", "-o", exe, "./testdata/target/main.go").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, c := range []struct {
		name  string
		args  []string
		want  map[string]string // text that each file contains
		error string            // expected in what it prints, if not empty
	}{
		{
			name: "both",
			want: map[string]string{"x_amd64.s": "ADDQ", "x_arm64.s": "MADD", "stub.go": "func F("},
		},
		{
			name: "declarations for each",
			args: []string{"-stub"},
			want: map[string]string{"x_amd64.s": "·Add(SB)", "x_arm64.s": "·Sub(SB)"},
		},
		{name: "stubs differ", args: []string{"-differ"}, error: "stubs for amd64 and arm64 differ"},
		{name: "one fails", args: []string{"-fail", "arm64"}, error: "generating arm64: exit status 3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			args := []string{"-arch", "amd64,arm64", "-out", filepath.Join(dir, "x.s"), "-pkg", "x"}
			if !slices.Contains(c.args, "-stub") {
				args = append(args, "-stubs", filepath.Join(dir, "stub.go"))
			}
			cmd := exec.Command(exe, append(args, c.args...)...)
			out, err := cmd.CombinedOutput()
			if (err != nil) != (c.error != "") || !strings.Contains(string(out), c.error) {
				t.Fatalf("%v\n%s\nexpect error %q", err, out, c.error)
			}
			for name, text := range c.want {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(b), text) || !strings.Contains(string(b), "-arch amd64,arm64") {
					t.Errorf("%s: expect %q and the arguments as given:\n%s", name, text, b)
				}
			}
		})
	}
}

// TestOutputs runs a generator and checks what it prints and which files it
// writes.
//
//nolint:gocognit // table-driven test; splitting the checks would only add indirection, not clarity.
func TestOutputs(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "generator")
	if out, err := exec.Command(test.GoTool(), "build", "-o", exe, "./testdata/outputs/main.go").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const both = "amd64,arm64"
	for _, c := range []struct {
		name   string
		args   []string
		stdout []string // that it contains, each once
		files  map[string]string
		error  string // expected on stderr, if not empty
	}{
		{name: "default", stdout: []string{"TEXT ·F(SB)", "ADDQ "}},
		{name: "assembly and stubs", args: []string{"-stubs", "-"}, stdout: []string{"ADDQ ", "\nfunc F("}},
		{name: "one", args: []string{"-arch", "arm64"}, stdout: []string{"TEXT ·F(SB)", "ADD "}},
		{name: "one to dash", args: []string{"-arch", "arm64", "-out", "-", "-stubs", "-"}, stdout: []string{"ADD ", "\nfunc F("}},
		{name: "both", args: []string{"-arch", both, "-out", "x.s"}, files: map[string]string{"x_amd64.s": "ADDQ ", "x_arm64.s": "ADD "}},
		{name: "both, stubs to dash", args: []string{"-arch", both, "-out", "x.s", "-stubs", "-"}, stdout: []string{"package ", "\nfunc F("}, files: map[string]string{"x_amd64.s": "ADDQ ", "x_arm64.s": "ADD "}},
		{name: "both to default", args: []string{"-arch", both}, error: "needs a file name for -out"},
		{name: "both to dash", args: []string{"-arch", both, "-out", "-"}, error: "needs a file name for -out"},
		{name: "unknown", args: []string{"-arch", "riscv64"}, error: `"riscv64" not supported`},
		{name: "arch and arm64", args: []string{"-arch", "amd64", "-arm64", "x.s"}, error: "cannot be used together"},

		{name: "renamed", args: []string{"-name", "F_amd64", "-arch", both, "-out", "x.s"}, files: map[string]string{"x_amd64.s": "TEXT ·F_amd64(SB)", "x_arm64.s": "TEXT ·F_arm64(SB)"}},
		{name: "renamed with stubs", args: []string{"-name", "F_amd64", "-arch", both, "-out", "x.s", "-stubs", "s.go"}, error: "stubs for amd64 and arm64 differ"},
		{name: "renamed with stubs by -arm64", args: []string{"-name", "F_bmi2", "-arm64", "x.s", "-stubs", "s.go"}, error: "stubs for amd64 and arm64 differ"},
		{name: "renamed alone", args: []string{"-name", "F_amd64", "-arch", "arm64", "-out", "x.s", "-stubs", "s.go"}, files: map[string]string{"x_arm64.s": "TEXT ·F_arm64(SB)", "s.go": "func F_arm64("}},
		{name: "not renamed alone", args: []string{"-name", "F_amd64", "-arch", "amd64", "-out", "x.s", "-stubs", "s.go"}, files: map[string]string{"x_amd64.s": "TEXT ·F_amd64(SB)", "s.go": "func F_amd64("}},
	} {
		for _, target := range []bool{false, true} {
			if target && slices.Contains(c.args, "-arm64") {
				continue // another error
			}
			t.Run(fmt.Sprintf("%s/target=%v", c.name, target), func(t *testing.T) {
				var stdout, stderr strings.Builder
				cmd := exec.Command(exe, append([]string{"-pkg", "x", fmt.Sprintf("-target=%v", target)}, c.args...)...)
				cmd.Dir, cmd.Stdout, cmd.Stderr = t.TempDir(), &stdout, &stderr
				err := cmd.Run()
				if (err != nil) != (c.error != "") || !strings.Contains(stderr.String(), c.error) {
					t.Fatalf("%v\n%s\nexpect error %q", err, stderr.String(), c.error)
				}
				for _, text := range c.stdout {
					if n := strings.Count(stdout.String(), text); n != 1 {
						t.Errorf("printed %q %d times:\n%s", text, n, stdout.String())
					}
				}
				if len(c.stdout) == 0 && stdout.Len() > 0 {
					t.Errorf("printed:\n%s", stdout.String())
				}
				if c.error != "" {
					return
				}
				files, err := os.ReadDir(cmd.Dir)
				if err != nil {
					t.Fatal(err)
				}
				if len(files) != len(c.files) {
					t.Errorf("wrote %v; expect %d files", files, len(c.files))
				}
				for name, text := range c.files {
					if b, err := os.ReadFile(filepath.Join(cmd.Dir, name)); err != nil || !strings.Contains(string(b), text) {
						t.Errorf("%s: error %v; expect %q in\n%s", name, err, text, b)
					}
				}
			})
		}
	}
}
