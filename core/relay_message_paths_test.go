package core

import "testing"

func TestRelaySourcePathHintDoesNotTreatURLsOrRelativePathsAsLocalFiles(t *testing.T) {
	for _, message := range []string{`Read D:\Projects\app\file.go`, "Review `/workspace/project/file.go`", `"\\server\share\file.txt"`, "/home/agent/src/a.go"} {
		if !hasRelaySourcePath(message) {
			t.Fatal("missing source-path hint", message)
		}
	}
	for _, message := range []string{"Read src/a.go", "https://example.invalid/workspace/a", "target=codex@pc share=project path=docs/README.md"} {
		if hasRelaySourcePath(message) {
			t.Fatal("non-path was classified as absolute", message)
		}
	}
}
