package testcli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFixtureReportsOutputFailure(t *testing.T) {
	reader, writer := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []Fixture{{Stdout: []string{"response"}}, {Stderr: "diagnostic"}} {
		code, err := run(fixture, writer, writer)
		if code == 0 || !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("fixture accepted failed output: code=%d err=%v", code, err)
		}
	}
}

func TestMissingFixtureDoesNotReenterSuite(t *testing.T) {
	dir := t.TempDir()
	fixture, err := readFixture(filepath.Join(dir, fixtureExecutableName))
	if fixture != nil || !os.IsNotExist(err) {
		t.Fatalf("missing copied CLI fixture accepted: %+v, %v", fixture, err)
	}
	fixture, err = readFixture(filepath.Join(dir, "package.test.exe"))
	if fixture != nil || err != nil {
		t.Fatalf("normal test executable was treated as a copied CLI: %+v, %v", fixture, err)
	}
}
