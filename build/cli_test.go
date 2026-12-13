package build

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/honeycombio/avo/internal/test"
	"github.com/honeycombio/avo/printer"
)

// TestOutFlagWritesFile checks that -out (without -arch) writes to the named
// file. The lazy-output plumbing added for -arch left goasm's writer at its
// stdout default, so Build must open the -out file rather than fall through to
// stdout.
func TestOutFlagWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.s")

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	f := NewFlags(fs)
	if err := fs.Parse([]string{"-out", path}); err != nil {
		t.Fatal(err)
	}

	p := f.goasm.Build(printer.Config{})
	if p == nil {
		t.Fatal("no goasm output pass built for -out")
	}
	if f.goasm.w == os.Stdout {
		t.Fatal("-out was ignored: goasm still routed to stdout")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("-out did not create %s: %v", path, err)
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
		{"", []string{"-arch", "amd64, arm64,"}, []string{"amd64", "arm64"}},
		{"", []string{"-arch", "arm64,arm64"}, []string{"arm64"}},
		{"arm64", []string{"-arch", "amd64,arm64"}, []string{"arm64"}},
		{"arm64", []string{"-arch", "amd64"}, []string{"amd64"}},
		{"", []string{"-arch", "riscv64"}, nil},
		{"", []string{"-arch", "amd64,riscv64"}, nil},
		{"", []string{"-arch", ","}, nil},
		{"", []string{"-arm64", "x.s"}, nil},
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
