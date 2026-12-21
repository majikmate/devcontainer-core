// SPDX-License-Identifier: MIT
// © 2026 Hannes Stauss (scalarion@nimblescape.com)
// Licensed under the MIT License. See LICENSE in the repository root for details.

package layer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOutputIgnoresStandardError(t *testing.T) {
	lt := NewT()
	// Like "deno run --check": a message on standard error, the result on standard output
	out := lt.Output("output", "sh", "-c", "echo 'Check file:///check.ts' >&2; echo 2")
	if out != "2" || lt.Failures != 0 {
		t.Fatalf("got %q with %d failures, want \"2\" without failures", out, lt.Failures)
	}
}

func TestOutputInUsesDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	lt := NewT()
	if out := lt.OutputIn("ls", dir, "ls"); out != "marker" {
		t.Fatalf("got %q, want \"marker\"", out)
	}
}

func TestOutputRecordsFailure(t *testing.T) {
	lt := NewT()
	if out := lt.Output("fails", "sh", "-c", "echo partial; exit 3"); out != "" || lt.Failures != 1 {
		t.Fatalf("got %q with %d failures, want empty output and 1 failure", out, lt.Failures)
	}
}

func TestPrivilegedTestsLine(t *testing.T) {
	output := "--- Test of layer docker\n  ok    command docker\n" + PrivilegedTestsLine([]string{"docker", "other"}) + "\nAll layer tests passed.\n"
	got := PrivilegedTestLayers(output)
	if len(got) != 2 || got[0] != "docker" || got[1] != "other" {
		t.Fatalf("got %q, want [docker other]", got)
	}
	if got := PrivilegedTestLayers("All layer tests passed.\n"); got != nil {
		t.Fatalf("got %q without the line, want none", got)
	}
}
