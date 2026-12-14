package test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// BuildProgram builds a program of its own module from the contents of its files, by
// name. It returns the path of the executable. The environment is in addition to that
// of the test.
func BuildProgram(t *testing.T, files map[string][]byte, env ...string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, content []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", []byte("module program\n\ngo 1.23\n"))
	for name, content := range files {
		write(name, content)
	}
	exe := filepath.Join(dir, "program.exe")
	cmd := exec.Command(GoTool(), "build", "-o", exe, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=")
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %v: %v\n%s", env, err, out)
	}
	return exe
}

// RunProgram runs a command and returns the lines it prints.
func RunProgram(t *testing.T, command ...string) []string {
	t.Helper()
	cmd := exec.Command(command[0], command[1:]...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v\n%s%s", command, err, out, &stderr)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}
