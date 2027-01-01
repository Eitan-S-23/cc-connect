package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
	"github.com/google/uuid"
)

func closeClaudeRetryResource(resource io.Closer) {
	if err := resource.Close(); err != nil {
		slog.Warn("close Claude native maintenance resource", "error", err)
	}
}

func validateClaudeRetryPath(target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	var components []string
	for current := abs; ; current = filepath.Dir(current) {
		components = append(components, current)
		if filepath.Dir(current) == current {
			break
		}
	}
	for i := len(components) - 1; i >= 0; i-- {
		info, err := os.Lstat(components[i])
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("native retry cleanup refuses linked paths")
		}
		if err := validateClaudeRetryComponent(components[i]); err != nil {
			return err
		}
	}
	return nil
}

func openClaudeRetryRoot(config, work, id string) (*os.Root, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return nil, core.ErrSessionResumeUnsafe
	}
	dir := findProjectDirInConfigDir(config, work)
	if dir == "" {
		return nil, fmt.Errorf("native Claude retry history is unavailable")
	}
	for _, path := range []string{dir, filepath.Join(dir, id+".jsonl"), filepath.Join(dir, "repair-backups")} {
		if err := validateClaudeRetryPath(path); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(dir)
}

func readClaudeRetryHistory(ctx context.Context, file *os.File) ([]byte, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxClaudeMaintenanceBytes {
		return nil, nil, fmt.Errorf("invalid native Claude history size/type")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxClaudeMaintenanceBytes+1))
	if err != nil || int64(len(data)) != info.Size() || !bytes.HasSuffix(data, []byte{'\n'}) {
		return nil, nil, fmt.Errorf("native Claude history is not settled")
	}
	return data, info, nil
}

func (cs *claudeSession) CaptureRetryHistory(ctx context.Context, prompt string) (core.RetryHistoryCheckpoint, error) {
	id := cs.CurrentSessionID()
	root, err := openClaudeRetryRoot(cs.sessionConfigDir, cs.workDir, id)
	if err != nil {
		return core.RetryHistoryCheckpoint{}, err
	}
	defer closeClaudeRetryResource(root)
	file, err := root.Open(id + ".jsonl")
	if err != nil {
		return core.RetryHistoryCheckpoint{}, err
	}
	defer closeClaudeRetryResource(file)
	store := core.RecoveryContextDigest(filepath.Join(root.Name(), id+".jsonl"))
	return cs.retryHistoryCapture.Capture(ctx, file, id, prompt, store, maxClaudeMaintenanceBytes)
}

func (a *Agent) CleanRetryHistory(ctx context.Context, id string, request core.RetryHistoryRequest) (core.RetryHistoryResult, error) {
	if !a.retryCleanupMu.TryLock() {
		return core.RetryHistoryResult{}, fmt.Errorf("another Claude retry cleanup is in progress")
	}
	defer a.retryCleanupMu.Unlock()
	config, work, err := a.sessionStorePaths()
	if err != nil {
		return core.RetryHistoryResult{}, err
	}
	return cleanClaudeRetryHistory(ctx, config, work, id, request, nil)
}

func writeClaudeRetryFile(file *os.File, data []byte) error {
	_, err := file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

func replaceClaudeRetryHistory(ctx context.Context, root *os.Root, name string, source *os.File, info os.FileInfo, original, updated []byte) (bool, error) {
	temporary := ".cc-connect-retry-cleanup-" + uuid.NewString() + ".jsonl"
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := root.Remove(temporary); err != nil && !os.IsNotExist(err) {
			slog.Warn("remove native retry temporary", "error", err)
		}
	}()
	if err := preserveClaudeRetryPermissions(file, info); err != nil {
		_ = file.Close()
		return false, err
	}
	if err := writeClaudeRetryFile(file, updated); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	current, err := statClaudeRetryHistory(root, name)
	if err != nil || !os.SameFile(info, current) || current.Size() != int64(len(original)) {
		return false, fmt.Errorf("native Claude history identity changed")
	}
	if err := assertClaudeRetryClosed(ctx, info); err != nil {
		return false, err
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	check, _, err := readClaudeRetryHistory(ctx, source)
	if err != nil || !bytes.Equal(check, original) {
		return false, fmt.Errorf("native Claude history changed before replacement")
	}
	if err := root.Rename(temporary, name); err != nil {
		return false, err
	}
	if err := syncClaudeRetryDirectory(root); err != nil {
		return true, err
	}
	verified, err := root.Open(name)
	if err != nil {
		return true, err
	}
	data, _, readErr := readClaudeRetryHistory(ctx, verified)
	if err := errors.Join(readErr, verified.Close()); err != nil {
		return true, err
	}
	if !bytes.Equal(data, updated) {
		return true, fmt.Errorf("native Claude retry read-back failed")
	}
	return true, nil
}

func cleanClaudeRetryHistory(ctx context.Context, config, work, id string, request core.RetryHistoryRequest, afterReplace func() error) (result core.RetryHistoryResult, err error) {
	defer func() {
		if err != nil {
			result.LocalHistoryEdits = nil
		}
	}()
	root, err := openClaudeRetryRoot(config, work, id)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	name := id + ".jsonl"
	store := core.RecoveryContextDigest(filepath.Join(root.Name(), name))
	for _, cp := range request.Checkpoints() {
		if cp.StoreDigest != store {
			return result, core.ErrSessionResumeUnsafe
		}
	}
	file, err := lockClaudeRetryHistory(ctx, filepath.Join(root.Name(), name))
	if err != nil {
		return result, fmt.Errorf("native Claude history is still in use: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	original, info, err := readClaudeRetryHistory(ctx, file)
	if err != nil || info.Mode().Perm()&0222 == 0 {
		return result, fmt.Errorf("native Claude history cannot be exclusively repaired")
	}
	bound, err := statClaudeRetryHistory(root, name)
	if err != nil || !os.SameFile(info, bound) {
		return result, core.ErrSessionResumeUnsafe
	}
	updated, stats, err := buildClaudeRetryCleanup(ctx, original, id, request)
	if err != nil {
		return result, err
	}
	result = stats
	if bytes.Equal(original, updated) {
		return result, nil
	}
	backupDirectory := core.RetryHistoryBackupDirectory(id)
	if err := validateClaudeRetryPath(filepath.Join(root.Name(), backupDirectory)); err != nil {
		return result, err
	}
	if err := core.CheckRetryHistoryBackupBudget(root, backupDirectory, int64(len(original)), request.BackupBudgetBytes); err != nil {
		return result, err
	}
	if err := root.MkdirAll(backupDirectory, 0700); err != nil {
		return result, err
	}
	backup := filepath.Join(backupDirectory, id+".retry-"+uuid.NewString()+".jsonl")
	backupFile, err := root.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	if err := writeClaudeRetryFile(backupFile, original); err != nil {
		return result, err
	}
	result.BackupPath = filepath.Join(root.Name(), backup)
	replaced, err := replaceClaudeRetryHistory(ctx, root, name, file, info, original, updated)
	if err == nil && afterReplace != nil {
		err = afterReplace()
	}
	if err != nil && replaced {
		rollback := func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			current, openErr := lockClaudeRetryHistory(ctx, filepath.Join(root.Name(), name))
			if openErr != nil {
				return openErr
			}
			defer closeClaudeRetryResource(current)
			data, currentInfo, readErr := readClaudeRetryHistory(ctx, current)
			if readErr != nil || !bytes.Equal(data, updated) {
				return fmt.Errorf("native Claude history changed after replacement; retain backup")
			}
			_, restoreErr := replaceClaudeRetryHistory(ctx, root, name, current, currentInfo, updated, original)
			return restoreErr
		}
		err = errors.Join(err, rollback())
	}
	return result, err
}

type retryClaudeRow struct {
	start, end      int64
	fields, message map[string]json.RawMessage
}

func retryClaudeString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}
func retryClaudeBool(raw json.RawMessage) bool {
	var value bool
	_ = json.Unmarshal(raw, &value)
	return value
}

func retryClaudeText(raw json.RawMessage) (string, bool) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, true
	}
	var content []map[string]json.RawMessage
	if json.Unmarshal(raw, &content) != nil || len(content) != 1 || retryClaudeString(content[0]["type"]) != "text" {
		return "", false
	}
	return retryClaudeString(content[0]["text"]), true
}

type retryClaudeFacts struct {
	users                            int
	matched, failed, useful, success bool
}

func classifyClaudeRetry(rows []retryClaudeRow, cp core.RetryHistoryCheckpoint, end int64) retryClaudeFacts {
	var facts retryClaudeFacts
	for _, row := range rows {
		if row.start < cp.Offset || row.start >= end {
			continue
		}
		if retryClaudeBool(row.fields["isSidechain"]) {
			facts.useful = true
			continue
		}
		kind := retryClaudeString(row.fields["type"])
		text, safe := retryClaudeText(row.message["content"])
		switch kind {
		case "user":
			facts.users++
			facts.matched = facts.matched || safe && core.RecoveryContextDigest(text) == cp.PromptDigest
			if !safe {
				facts.useful = true
			}
		case "assistant":
			if retryClaudeBool(row.fields["isApiErrorMessage"]) {
				facts.failed = true
				if !safe {
					facts.useful = true
				}
			} else if safe && (text != "" || retryClaudeString(row.message["stop_reason"]) == "end_turn") {
				facts.success, facts.useful = true, true
			} else {
				facts.useful = true
			}
		case "system":
			switch retryClaudeString(row.fields["subtype"]) {
			case "api_error":
				facts.failed = true
			case "compact_boundary":
				facts.useful = true
			}
		case "result":
			if retryClaudeBool(row.fields["is_error"]) {
				facts.failed = true
			} else if retryClaudeString(row.fields["subtype"]) == "success" {
				facts.success = true
			}
		}
	}
	return facts
}

func encodeClaudeRetry(value any) (json.RawMessage, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}

func buildClaudeRetryCleanup(ctx context.Context, original []byte, id string, request core.RetryHistoryRequest) ([]byte, core.RetryHistoryResult, error) {
	var result core.RetryHistoryResult
	if !utf8.Valid(original) {
		return nil, result, fmt.Errorf("native Claude history is not UTF-8")
	}
	if err := core.ValidateRetryHistoryRequest(original, id, request); err != nil {
		return nil, result, err
	}
	var rows []retryClaudeRow
	var offset int64
	seen := make(map[string]bool)
	for _, line := range bytes.SplitAfter(original, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		row := retryClaudeRow{start: offset, end: offset + int64(len(line)), message: make(map[string]json.RawMessage)}
		if json.Unmarshal(line, &row.fields) != nil || row.fields == nil {
			return nil, result, fmt.Errorf("invalid native Claude retry record")
		}
		if thread := retryClaudeString(row.fields["sessionId"]); thread != "" && thread != id {
			return nil, result, core.ErrSessionResumeUnsafe
		}
		kind := retryClaudeString(row.fields["type"])
		if kind == "user" || kind == "assistant" {
			uid := retryClaudeString(row.fields["uuid"])
			if retryClaudeString(row.fields["sessionId"]) != id || uid == "" || seen[uid] || json.Unmarshal(row.fields["message"], &row.message) != nil {
				return nil, result, fmt.Errorf("native Claude retry message identity is ambiguous")
			}
			seen[uid] = true
			if retryClaudeString(row.message["role"]) != kind {
				return nil, result, fmt.Errorf("native Claude retry role mismatch")
			}
		}
		rows = append(rows, row)
		offset = row.end
	}
	success := classifyClaudeRetry(rows, request.Succeeded, request.SuccessEnd(int64(len(original))))
	if success.users != 1 || !success.matched || !success.success || success.failed {
		return nil, result, fmt.Errorf("%w: native Claude terminal success is not corroborated by this transcript", core.ErrRetryHistorySuccessUnconfirmed)
	}
	updated := bytes.Clone(original)
	keepFailureSummary := true
	for index, cp := range request.Failed {
		end := request.Succeeded.Offset
		if index+1 < len(request.Failed) {
			end = request.Failed[index+1].Offset
		}
		facts := classifyClaudeRetry(rows, cp, end)
		if facts.users != 1 || !facts.matched || (!facts.failed && !cp.HasBridgeFailureProof(request.Succeeded)) || facts.useful || facts.success {
			continue
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return nil, result, err
			}
			if row.start < cp.Offset || row.start >= end {
				continue
			}
			kind := retryClaudeString(row.fields["type"])
			text, safe := retryClaudeText(row.message["content"])
			value := text
			failure := kind == "assistant" && retryClaudeBool(row.fields["isApiErrorMessage"])
			if safe && kind == "user" && !cp.KeepRequest && !core.HasRecoveredHistoryEnvelope(text) {
				value = core.RetryHistoryReplacement(text)
			} else if failure && safe {
				value = ""
				if keepFailureSummary {
					value = text
					if len([]rune(value)) > 240 {
						value = string([]rune(value)[:240])
					}
					keepFailureSummary = false
				}
			}
			if value == text {
				continue
			}
			var plain string
			if json.Unmarshal(row.message["content"], &plain) == nil {
				row.message["content"], _ = encodeClaudeRetry(value)
			} else {
				var content []map[string]json.RawMessage
				_ = json.Unmarshal(row.message["content"], &content)
				content[0]["text"], _ = encodeClaudeRetry(value)
				row.message["content"], _ = encodeClaudeRetry(content)
			}
			row.fields["message"], _ = encodeClaudeRetry(row.message)
			encoded, err := encodeClaudeRetry(row.fields)
			bodyEnd := row.end
			for bodyEnd > row.start && (updated[bodyEnd-1] == '\n' || updated[bodyEnd-1] == '\r') {
				bodyEnd--
			}
			if err != nil || int64(len(encoded)) > bodyEnd-row.start {
				return nil, result, fmt.Errorf("claude retry cleanup cannot preserve record offsets")
			}
			copy(updated[row.start:bodyEnd], encoded)
			for i := row.start + int64(len(encoded)); i < bodyEnd; i++ {
				updated[i] = ' '
			}
			if failure {
				result.Failures++
			} else {
				result.Requests++
			}
			if localEdit, ok := cp.LocalHistoryEdit(kind, text, value); ok {
				result.LocalHistoryEdits = append(result.LocalHistoryEdits, localEdit)
			}
			result.Bytes += len(text) - len(value)
		}
	}
	return updated, result, nil
}

var _ core.RetryHistoryCheckpointProvider = (*claudeSession)(nil)
var _ core.SessionRetryHistoryCleaner = (*Agent)(nil)
