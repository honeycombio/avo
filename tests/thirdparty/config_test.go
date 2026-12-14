package thirdparty

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		Name           string
		Item           interface{ Validate() error }
		ErrorSubstring string
	}{
		{
			Name:           "step_missing_name",
			Item:           &Step{},
			ErrorSubstring: "missing name",
		},
		{
			Name: "step_missing_commands",
			Item: &Step{
				Name: "Setup",
			},
			ErrorSubstring: "missing commands",
		},
		{
			Name: "project_missing_default_branch",
			Item: &Project{
				Repository: GithubRepository{Owner: "octocat", Name: "hello-world"},
			},
			ErrorSubstring: "missing default branch",
		},
		{
			Name: "project_missing_version",
			Item: &Project{
				Repository:    GithubRepository{Owner: "octocat", Name: "hello-world"},
				DefaultBranch: "main",
			},
			ErrorSubstring: "missing version",
		},
		{
			Name: "project_missing_packages",
			Item: &Project{
				Repository:    GithubRepository{Owner: "octocat", Name: "hello-world"},
				DefaultBranch: "main",
				Version:       "v0.1.1",
			},
			ErrorSubstring: "missing packages",
		},
		{
			Name: "project_package_error",
			Item: &Project{
				Repository:    GithubRepository{Owner: "octocat", Name: "hello-world"},
				DefaultBranch: "main",
				Version:       "v0.1.1",
				Packages: []*Package{
					{},
				},
			},
			ErrorSubstring: "package root: missing module",
		},
		{
			Name:           "package_missing_module",
			Item:           &Package{},
			ErrorSubstring: "missing module",
		},
		{
			Name: "package_no_generate_commands",
			Item: &Package{
				Module: "avo/go.mod",
			},
			ErrorSubstring: "no generate commands",
		},
		{
			Name: "package_invalid_generate_commands",
			Item: &Package{
				Module: "avo/go.mod",
				Generate: []*Step{
					{},
				},
			},
			ErrorSubstring: "generate step: missing name",
		},
		{
			Name: "package_absolute_toolchain",
			Item: &Package{
				Module:    "avo/go.mod",
				Toolchain: "/usr/local/go",
				Generate: []*Step{
					{Name: "Generate", Commands: []string{"go generate ./..."}},
				},
			},
			ErrorSubstring: "toolchain must be relative",
		},
		{
			Name: "projects_invalid_package",
			Item: Projects{
				{
					Repository: GithubRepository{Owner: "octocat", Name: "hello-world"},
				},
			},
			ErrorSubstring: "missing default branch",
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			err := c.Item.Validate()
			if err == nil {
				t.Fatal("expected error; got nil")
			}
			if !strings.Contains(err.Error(), c.ErrorSubstring) {
				t.Fatalf("expected error message to contain %q; got %q", c.ErrorSubstring, err)
			}
		})
	}
}

func TestPackageGOROOT(t *testing.T) {
	c := &Context{
		AvoDirectory:        "avo",
		RepositoryDirectory: "repo",
	}
	cases := []struct {
		Name    string
		Package *Package
		Expect  string
	}{
		{
			Name:    "ambient",
			Package: &Package{},
			Expect:  "",
		},
		{
			Name:    "repository_root",
			Package: &Package{Root: ".", Toolchain: "."},
			Expect:  "repo",
		},
		{
			Name:    "relative_to_root",
			Package: &Package{Root: "sub", Toolchain: "toolchain"},
			Expect:  filepath.Join("repo", "sub", "toolchain"),
		},
		{
			Name:    "relative_to_sub_package",
			Package: &Package{SubPackage: "pkg", Toolchain: "toolchain"},
			Expect:  filepath.Join("repo", "pkg", "toolchain"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			if got := tc.Package.GOROOT(c); got != tc.Expect {
				t.Fatalf("got %q; expect %q", got, tc.Expect)
			}
		})
	}
}

func TestLoadSuiteBad(t *testing.T) {
	r := strings.NewReader(`[{"unknown_field": "value"}]`)
	_, err := LoadSuite(r)
	if err == nil {
		t.Fatal("expected non-nil error")
	}
}

func TestLoadSuiteFileNotExist(t *testing.T) {
	s, err := LoadSuiteFile("does_not_exist")
	if s != nil {
		t.Fatal("expected nil return")
	}
	if err == nil {
		t.Fatal("expected non-nil error")
	}
}

func TestSuiteFileValid(t *testing.T) {
	s, err := LoadSuiteFile("suite.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, prj := range s.Projects {
		t.Logf("read: %s", prj.ID())
	}
	if len(s.Projects) == 0 {
		t.Fatal("no packages loaded")
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSuiteFileStepsValid(t *testing.T) {
	suite, err := LoadSuiteFile("suite.json")
	if err != nil {
		t.Fatal(err)
	}
	c := &Context{
		AvoDirectory:        "avo",
		RepositoryDirectory: "repo",
	}
	for _, prj := range suite.Projects {
		for _, pkg := range prj.Packages {
			for _, s := range pkg.Steps(c) {
				if err := s.Validate(); err != nil {
					t.Errorf("project %s: package %s: %s", prj.ID(), pkg.Name(), err)
				}
			}
		}
	}
}

func TestSuiteFileRoundtrip(t *testing.T) {
	s, err := LoadSuiteFile("suite.json")
	if err != nil {
		t.Fatal(err)
	}

	// Write and read back.
	buf := bytes.NewBuffer(nil)
	if err := StoreSuite(buf, s); err != nil {
		t.Fatal(err)
	}

	roundtrip, err := LoadSuite(buf)
	if err != nil {
		t.Fatal(err)
	}

	// Should be identical.
	if !reflect.DeepEqual(s, roundtrip) {
		t.Fatal("roundtrip mismatch")
	}
}

func TestPackageGOARCH(t *testing.T) {
	cases := []struct {
		RunsOn string
		Expect string
	}{
		{"", "amd64"},
		{"ubuntu-latest", "amd64"},
		{"ubuntu-24.04", "amd64"},
		{"ubuntu-24.04-arm", "arm64"},
	}
	for _, c := range cases {
		p := &Package{RunsOn: c.RunsOn}
		if got := p.GOARCH(); got != c.Expect {
			t.Errorf("RunsOn %q: GOARCH() = %q; expect %q", c.RunsOn, got, c.Expect)
		}
	}
}

func TestProjectsSelect(t *testing.T) {
	ps := Projects{
		{
			Repository: GithubRepository{Owner: "octocat", Name: "hello"},
			Packages:   []*Package{{}, {Label: "arm64"}, {SubPackage: "a/b"}},
		},
	}
	cases := []struct {
		Name  string
		IDs   []string
		Error string
	}{
		{Name: "one", IDs: []string{"octocat-hello"}},
		{Name: "several", IDs: []string{"octocat-hello-a-b", "octocat-hello-arm64"}},
		{Name: "unknown", IDs: []string{"octocat-hello", "octocat-bye"}, Error: `no test "octocat-bye"`},
		{Name: "empty", IDs: []string{""}, Error: `no test ""`},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ts, err := ps.Select(c.IDs)
			if c.Error != "" {
				if err == nil || err.Error() != c.Error {
					t.Fatalf("got error %v; expect %s", err, c.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, tst := range ts {
				got = append(got, tst.ID())
			}
			if !reflect.DeepEqual(got, c.IDs) {
				t.Fatalf("got %q; expect %q", got, c.IDs)
			}
		})
	}
}

// TestUpstreamGuard checks that the module replacement step fails if the
// generator still depends on upstream avo.
func TestUpstreamGuard(t *testing.T) {
	pkg := &Package{Module: "avo/go.mod"}
	var guard string
	for _, s := range pkg.Steps(&Context{AvoDirectory: "avo"}) {
		if s.Name == "Avo Module Replacement" {
			guard = s.Commands[len(s.Commands)-1]
		}
	}

	const replaced = "module m\n\nrequire github.com/honeycombio/avo v0.0.0\n"
	cases := []struct {
		Name   string
		Module string
		Expect bool
	}{
		{"replaced", replaced, true},
		{"other_module_of_same_owner", replaced + "require github.com/mmcloughlin/md4 v0.1.2\n", true},
		{"direct", "module m\n\nrequire github.com/mmcloughlin/avo v0.6.0\n", false},
		{"indirect", replaced + "require github.com/mmcloughlin/avo v0.6.0 // indirect\n", false},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(c.Module), 0o600); err != nil {
				t.Fatal(err)
			}
			// Further commands must not hide the failure in a workflow, which
			// runs all commands of a step as one script.
			cmd := exec.Command("bash", "-e", "-c", guard+"\ntrue")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); (err == nil) != c.Expect {
				t.Fatalf("passed = %v; expect %v\n%s", err == nil, c.Expect, out)
			}
		})
	}
}
