package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateStandaloneCommandUsesExactVerifiedRelease(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "align", true: "verification failure"}[fail], func(t *testing.T) {
			dir := t.TempDir()
			daemon := filepath.Join(dir, "cc-connect-daemon.exe")
			command := filepath.Join(dir, "cc-connect.exe")
			if err := os.WriteFile(daemon, []byte("service"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(command, []byte("old command"), 0700); err != nil {
				t.Fatal(err)
			}
			target, err := standaloneCommandPath(daemon, "windows")
			if err != nil || target != command {
				t.Fatal(target, err)
			}
			checks := 0
			err = alignVerifiedCommand(target, []byte("verified release"), "fork-v1.5.1-beta.36", func(path string) error {
				checks++
				bytes, err := os.ReadFile(path)
				if err != nil || string(bytes) != "verified release" {
					t.Fatal("verification used the wrong command")
				}
				if fail {
					return errors.New("wrong version")
				}
				return nil
			})
			if (err != nil) != fail || checks != 1 {
				t.Fatal("command verification was not enforced", err)
			}
			bytes, _ := os.ReadFile(command)
			want := "verified release"
			if fail {
				want = "old command"
			}
			if string(bytes) != want {
				t.Fatal("command install/rollback failed")
			}
			bytes, _ = os.ReadFile(daemon)
			if string(bytes) != "service" {
				t.Fatal("command alignment modified the running daemon")
			}
			if _, err := standaloneCommandPath(command, "windows"); err == nil {
				t.Fatal("a CLI process aligned an unrelated sibling")
			}
			if _, err := standaloneCommandPath(daemon, "linux"); err == nil {
				t.Fatal("Windows command alignment ran on another platform")
			}
		})
	}
}
