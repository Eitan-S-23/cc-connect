package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chenhg5/cc-connect/core"
)

type restartResult struct {
	ID       string `json:"id"`
	Error    string `json:"error,omitempty"`
	Rollback string `json:"rollback,omitempty"`
}

func writeRestartJSON(path string, value any) error {
	if err := core.CheckUpdatePath(path); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return core.AtomicWriteFile(path, data, 0o600)
}

func readRestartJSON(path string, value any) error {
	if err := core.CheckUpdatePath(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return fmt.Errorf("invalid restart metadata: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// PreparedRestart owns an independent task controller. Commit is called only
// after business state has been flushed and all services have been stopped.
type PreparedRestart struct {
	directory string
	id        string
}

func (p *PreparedRestart) Commit() error {
	if p == nil {
		return nil
	}
	var completed restartResult
	if err := readRestartJSON(filepath.Join(p.directory, "result.json"), &completed); err == nil {
		return fmt.Errorf("restart controller already finished before shutdown: %s", completed.Error)
	} else if !os.IsNotExist(err) {
		return err
	}
	return writeRestartJSON(filepath.Join(p.directory, "shutdown-ready.json"), restartResult{ID: p.id})
}
