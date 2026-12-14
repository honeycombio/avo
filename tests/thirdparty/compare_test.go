package thirdparty

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestPackageStepsRepeatable checks that building the steps does not change the
// package definition.
func TestPackageStepsRepeatable(t *testing.T) {
	pkg := &Package{
		SubPackage: "sub",
		Module:     "avo/go.mod",
		Setup:      []*Step{{Name: "Setup", Commands: []string{"true"}}},
		Generate:   []*Step{{Name: "Generate", WorkingDirectory: "avo", Commands: []string{"true"}}},
		Test:       []*Step{{Name: "Test", Commands: []string{"true"}}},
	}
	c := &Context{AvoDirectory: "/avo"}
	first := pkg.Steps(c)
	if second := pkg.Steps(c); !reflect.DeepEqual(first, second) {
		t.Error("second call returned different steps")
	}
	if got := pkg.Generate[0].WorkingDirectory; got != "avo" {
		t.Errorf("working directory of package step changed to %q", got)
	}
}

func TestPackageCompareStep(t *testing.T) {
	c := &Context{AvoDirectory: "/avo", BaseDirectory: "/base"}
	cases := []struct {
		Name    string
		Package *Package
		Expect  []string
	}{
		{
			Name: "root",
			Package: &Package{
				Module:   "go.mod",
				Generate: []*Step{{Commands: []string{"go generate"}}},
			},
			Expect: []string{
				"git add --all",
				"go mod edit -modfile=go.mod -replace=github.com/honeycombio/avo=/base",
				"go mod tidy -modfile=go.mod",
				"go generate",
				"/avo/tests/thirdparty/compare.sh title",
			},
		},
		{
			Name: "subdirectories",
			Package: &Package{
				SubPackage: "sub",
				Module:     "avo/asm.mod",
				Generate: []*Step{
					{WorkingDirectory: "avo", Commands: []string{"go run . -a", "go run . -b"}},
					{Commands: []string{"make"}},
				},
			},
			Expect: []string{
				"git add --all",
				"(cd sub/avo && go mod edit -modfile=asm.mod -replace=github.com/honeycombio/avo=/base)",
				"(cd sub/avo && go mod tidy -modfile=asm.mod)",
				"(cd sub/avo && go run . -a)",
				"(cd sub/avo && go run . -b)",
				"(cd sub && make)",
				"/avo/tests/thirdparty/compare.sh title",
			},
		},
	}
	for _, c2 := range cases {
		t.Run(c2.Name, func(t *testing.T) {
			// Steps for the version under test come first.
			c2.Package.Steps(c)
			s := c2.Package.CompareStep(c, "title")
			if err := s.Validate(); err != nil {
				t.Fatal(err)
			}
			if s.WorkingDirectory != "" {
				t.Errorf("working directory is %q; expect root of the repository", s.WorkingDirectory)
			}
			if !reflect.DeepEqual(s.Commands, c2.Expect) {
				t.Errorf("got:\n%s\nexpect:\n%s", strings.Join(s.Commands, "\n"), strings.Join(c2.Expect, "\n"))
			}
		})
	}
}

// script returns the path to one of the scripts for the packages workflow. The
// test is skipped if a program it needs is missing.
func script(t *testing.T, name string, needs ...string) string {
	t.Helper()
	for _, program := range append(needs, "bash") {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("requires %s", program)
		}
	}
	path, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// run a program in a directory and return what it writes to standard output.
func run(t *testing.T, dir string, env []string, name string, arg ...string) string {
	t.Helper()
	var stderr strings.Builder
	cmd := exec.Command(name, arg...)
	cmd.Dir = dir
	cmd.Stderr = &stderr
	// Ignore the environment when the tests themselves run in GitHub Actions.
	cmd.Env = append(os.Environ(), "GITHUB_EVENT_NAME=", "GITHUB_OUTPUT=", "GITHUB_STEP_SUMMARY=")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %q: %s\n%s", name, arg, err, stderr.String())
	}
	return string(out)
}

// git runs git commands in a repository. Every command is split at spaces.
func git(t *testing.T, dir string, commands ...string) {
	t.Helper()
	for _, command := range commands {
		args := append([]string{
			"-c", "user.name=test", "-c", "user.email=test@example.com",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
		}, strings.Fields(command)...)
		run(t, dir, nil, "git", args...)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCompareScript(t *testing.T) {
	compare := script(t, "compare.sh", "git", "awk")

	long := strings.Repeat("\tADDQ AX, BX\n", 20000)
	cases := []struct {
		Name    string
		File    string
		Base    string
		Test    string
		Changes string
		Summary []string // expected in the summary; nothing if empty
	}{
		{Name: "same", File: "a.s", Base: "\tRET\n", Test: "\tRET\n", Changes: "none"},
		{Name: "not_generated_code", File: "go.mod", Base: "module a\n", Test: "module b\n", Changes: "none"},
		{
			Name:    "assembly",
			File:    "a.s",
			Base:    "\tMOVQ AX, BX\n\tNOP\n\tRET\n",
			Test:    "\tMOVQ AX, CX\n\tRET\n",
			Changes: "+1 -2",
			Summary: []string{"### title: +1 -2\n", "\n--- a/a.s\n+++ b/a.s\n", "\n-\tMOVQ AX, BX\n", "\n+\tMOVQ AX, CX\n", "</details>\n"},
		},
		{
			Name:    "stubs",
			File:    "a.go",
			Base:    "package a\n",
			Test:    "package a\n\nfunc f()\n",
			Changes: "+2 -0",
			Summary: []string{"\n+func f()\n"},
		},
		{
			Name:    "truncated",
			File:    "a.s",
			Base:    "\tRET\n",
			Test:    long,
			Changes: "+20000 -1",
			Summary: []string{"\n... truncated: see the log of the job for the rest\n````\n", "</details>\n"},
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			dir, out := t.TempDir(), t.TempDir()
			output, summary := filepath.Join(out, "output"), filepath.Join(out, "summary")
			write(t, output, "")
			write(t, summary, "")

			// The version under test is in the index, the base in the working tree.
			git(t, dir, "init -q")
			write(t, filepath.Join(dir, c.File), c.Test)
			git(t, dir, "add --all")
			write(t, filepath.Join(dir, c.File), c.Base)

			env := []string{"GITHUB_OUTPUT=" + output, "GITHUB_STEP_SUMMARY=" + summary}
			log := run(t, dir, env, compare, "title")
			if expect := "Changes to generated code: " + c.Changes + "\n"; !strings.HasPrefix(log, expect) {
				t.Errorf("log does not start with %q:\n%.500s", expect, log)
			}
			if got, expect := read(t, output), "changes="+c.Changes+"\n"; got != expect {
				t.Errorf("got output %q; expect %q", got, expect)
			}

			got := read(t, summary)
			if len(c.Summary) == 0 && got != "" {
				t.Errorf("expected no summary; got:\n%.500s", got)
			}
			if len(got) > 1<<20 {
				t.Errorf("summary of %d bytes is over the limit of GitHub", len(got))
			}
			for _, expect := range c.Summary {
				if !strings.Contains(got, expect) {
					t.Errorf("summary does not contain %q:\n%.500s", expect, got)
				}
			}

			// The same, outside of GitHub Actions.
			if local := run(t, dir, nil, compare, "title"); local != log {
				t.Errorf("got different log without GitHub Actions:\n%.500s", local)
			}
		})
	}
}

func TestBaseScript(t *testing.T) {
	base := script(t, "base.sh", "git", "grep", "sed")

	// Upstream repository, with a pull request merged into a later commit than
	// the one it started from.
	upstream := t.TempDir()
	commit := func(version string) {
		write(t, filepath.Join(upstream, "version"), version)
		git(t, upstream, "add version", "commit -q -m "+version)
	}
	git(t, upstream, "init -q -b main")
	for _, version := range []string{"v0.9.0", "v0.10.0", "v0.11.0-rc1"} {
		commit(version)
		git(t, upstream, "tag "+version)
	}
	git(t, upstream, "checkout -q -b pull")
	write(t, filepath.Join(upstream, "pull"), "")
	git(t, upstream, "add pull", "commit -q -m pull", "checkout -q main")
	commit("main")
	git(t, upstream, "checkout -q -b merge", "merge -q --no-ff -m merge pull", "checkout -q main")

	cases := []struct {
		Name   string
		Event  string
		Branch string
		Expect string
	}{
		{"pull_request", "pull_request", "merge", "main"},
		{"push", "push", "main", "v0.10.0"},
		{"local", "", "main", "v0.10.0"},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			// As shallow as the checkout in the workflow, without tags.
			tmp := t.TempDir()
			repo, dir := filepath.Join(tmp, "repo"), filepath.Join(tmp, "base")
			git(t, tmp, "clone -q --depth=2 --no-tags --branch "+c.Branch+" file://"+filepath.ToSlash(upstream)+" repo")

			run(t, repo, []string{"GITHUB_EVENT_NAME=" + c.Event}, base, dir)
			if got := read(t, filepath.Join(dir, "version")); got != c.Expect {
				t.Errorf("got version %q; expect %q", got, c.Expect)
			}
			if _, err := os.Stat(filepath.Join(dir, "pull")); err == nil {
				t.Error("base contains the pull request")
			}
		})
	}
}

func TestChangesScript(t *testing.T) {
	changes := script(t, "changes.sh", "jq")

	cases := []struct {
		Name   string
		Needs  string
		Expect string
	}{
		{
			Name:   "none",
			Needs:  `{"a": {"result": "success", "outputs": {"changes": "none"}}}`,
			Expect: "## Changes to generated code\n\nNone.\n\nUnchanged: 1.\n",
		},
		{
			Name: "all",
			Needs: `{
				"a": {"result": "success", "outputs": {"changes": "none"}},
				"b": {"result": "success", "outputs": {"changes": "+3 -0"}},
				"c": {"result": "failure", "outputs": {"changes": "+1 -2"}},
				"d": {"result": "failure", "outputs": {}},
				"e": {"result": "success", "outputs": {"changes": ""}},
				"f": {"result": "skipped", "outputs": {}}
			}`,
			Expect: "## Changes to generated code\n\n" +
				"| Test | Lines |\n| --- | --- |\n| b | +3 -0 |\n| c | +1 -2 |\n\n" +
				"Unchanged: 1.\n\nNot compared, see the log of the job: d, e.\n",
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			cmd := exec.Command(changes)
			cmd.Stdin = strings.NewReader(c.Needs)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s\n%s", err, out)
			}
			if got := string(out); got != c.Expect {
				t.Errorf("got:\n%s\nexpect:\n%s", got, c.Expect)
			}
		})
	}
}
