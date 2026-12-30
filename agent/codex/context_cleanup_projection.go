package codex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	_ "modernc.org/sqlite"
)

const contextProjectionDatabase = "thread_history_1.sqlite"

type contextProjection struct {
	db           *sql.DB
	tx           *sql.Tx
	items, state []map[string]any
	edits        []contextProjectionEdit
}

type contextProjectionEdit struct {
	turn, item, before, after string
}

func (p *contextProjection) close() error {
	if p == nil || p.db == nil {
		return nil
	}
	err := p.tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		err = nil
	}
	return errors.Join(err, p.db.Close())
}

func contextProjectionDSN(name string, writable bool) string {
	path := filepath.ToSlash(name)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	query := u.Query()
	query.Set("mode", "ro")
	if writable {
		query.Set("mode", "rw")
		query.Set("_txlock", "immediate")
	} else {
		query.Add("_pragma", "query_only(1)")
	}
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "temp_store(MEMORY)")
	u.RawQuery = query.Encode()
	return u.String()
}

func queryContextProjection(ctx context.Context, tx *sql.Tx, table, id string) ([]map[string]any, error) {
	query := "SELECT * FROM thread_items WHERE thread_id=? ORDER BY rollout_ordinal,turn_id,item_id"
	if table == "thread_history_projection_state" {
		query = "SELECT * FROM thread_history_projection_state WHERE thread_id=?"
	}
	rows, err := tx.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer closeContextResource(rows)
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var result []map[string]any
	textBytes := 0
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			row[name] = values[i]
		}
		if row["thread_id"] != id {
			return nil, fmt.Errorf("foreign thread in history projection")
		}
		if text, ok := row["item_json"].(string); ok {
			textBytes += len(text)
		}
		if len(result) >= 200000 || textBytes > maxEncryptedCleanupBytes {
			return nil, fmt.Errorf("history projection exceeds the cleanup limit")
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func openContextProjection(ctx context.Context, root *os.Root, id string, candidate contextHistoryCandidate, size int, writable bool) (*contextProjection, error) {
	name := filepath.Join(root.Name(), contextProjectionDatabase)
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := validateEncryptedCleanupPath(root.Name(), name+suffix); err != nil {
			return nil, err
		}
	}
	info, err := root.Stat(contextProjectionDatabase)
	if os.IsNotExist(err) {
		return &contextProjection{}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("native projection is not a regular database")
	}
	db, err := sql.Open("sqlite", contextProjectionDSN(name, writable))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	p := &contextProjection{db: db, tx: tx}
	failed := true
	defer func() {
		if failed {
			_ = p.close()
		}
	}()
	var triggers int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND tbl_name='thread_items'").Scan(&triggers); err != nil || triggers != 0 {
		return nil, fmt.Errorf("unexpected projection update triggers")
	}
	p.items, err = queryContextProjection(ctx, tx, "thread_items", id)
	if err != nil {
		return nil, fmt.Errorf("cannot read native thread items: %w", err)
	}
	p.state, err = queryContextProjection(ctx, tx, "thread_history_projection_state", id)
	if err != nil {
		return nil, fmt.Errorf("cannot read projection boundary: %w", err)
	}
	if len(p.items)+len(p.state) > 0 && (len(p.state) != 1 || p.state[0]["next_rollout_byte_offset"] != int64(size) || p.state[0]["next_rollout_ordinal"] != int64(candidate.records)) {
		return nil, fmt.Errorf("native history projection is not settled at the rollout boundary")
	}
	seen := make(map[string]string, len(candidate.mirrorKeepers))
	for digest, keeper := range candidate.mirrorKeepers {
		seen[digest] = keeper
	}
	retained := make(map[string]bool)
	retryMatched := make(map[[2]string]bool)
	if candidate.retryMode && candidate.retryUnmirrored && len(p.items) > 0 {
		return nil, fmt.Errorf("retry cleanup has no exact native mirror for the projected edits")
	}
	for _, row := range p.items {
		text, textOK := row["item_json"].(string)
		itemID, idOK := row["item_id"].(string)
		turnID, turnOK := row["turn_id"].(string)
		ordinal, ordinalOK := row["rollout_ordinal"].(int64)
		var item map[string]json.RawMessage
		if !textOK || !idOK || !turnOK || !ordinalOK || ordinal < 0 || ordinal >= int64(candidate.records) || json.Unmarshal([]byte(text), &item) != nil || cleanupJSONString(item["id"]) != itemID {
			return nil, fmt.Errorf("invalid native projection item identity")
		}
		if candidate.retryMode {
			key := [2]string{turnID, itemID}
			if edit, found := candidate.retryEdits[key]; found {
				var before, native any
				if json.Unmarshal([]byte(text), &before) != nil || json.Unmarshal([]byte(edit.before), &native) != nil || !reflect.DeepEqual(before, native) {
					return nil, fmt.Errorf("retry projection differs from its exact native mirror")
				}
				p.edits = append(p.edits, contextProjectionEdit{turnID, itemID, text, edit.after})
				retryMatched[key] = true
			}
			continue
		}
		var content []struct{ Type, Text string }
		if strings.EqualFold(cleanupJSONString(item["type"]), "UserMessage") && json.Unmarshal(item["content"], &content) == nil {
			for _, part := range content {
				if head, _, ok := core.RecoveredHistorySpan(part.Text); ok {
					digest := core.RecoveryContextDigest(head)
					if seen[digest] == itemID || seen[digest] == "" {
						retained[digest] = true
					}
				}
			}
		}
		updated, snapshots, failures, _, _, _, err := cleanContextMessage(json.RawMessage(text), false, seen, candidate.failures[turnID])
		if err != nil {
			return nil, err
		}
		if snapshots+failures > 0 {
			p.edits = append(p.edits, contextProjectionEdit{turnID, itemID, text, string(updated)})
		}
	}
	if candidate.retryMode && len(p.items) > 0 && len(retryMatched) != len(candidate.retryEdits) {
		return nil, fmt.Errorf("retry projection is missing an exact native item")
	}
	for _, edit := range p.edits {
		var item struct{ Content []struct{ Text string } }
		_ = json.Unmarshal([]byte(edit.before), &item)
		for _, part := range item.Content {
			if head, _, ok := core.RecoveredHistorySpan(part.Text); ok && !retained[core.RecoveryContextDigest(head)] {
				return nil, fmt.Errorf("first snapshot is missing from the native projection")
			}
		}
	}
	current, err := root.Stat(contextProjectionDatabase)
	if err != nil || !os.SameFile(info, current) {
		return nil, fmt.Errorf("native projection identity changed")
	}
	failed = false
	return p, nil
}

func (p *contextProjection) apply(ctx context.Context, id string) error {
	if p.tx == nil {
		return nil
	}
	for _, edit := range p.edits {
		result, err := p.tx.ExecContext(ctx, "UPDATE thread_items SET item_json=? WHERE thread_id=? AND turn_id=? AND item_id=? AND item_json=?", edit.after, id, edit.turn, edit.item, edit.before)
		if err != nil {
			return fmt.Errorf("update selected history projection: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return fmt.Errorf("projection write count mismatch")
		}
	}
	after, err := queryContextProjection(ctx, p.tx, "thread_items", id)
	if err != nil {
		return err
	}
	expected := p.expectedItems()
	state, stateErr := queryContextProjection(ctx, p.tx, "thread_history_projection_state", id)
	if stateErr != nil || !reflect.DeepEqual(after, expected) || !reflect.DeepEqual(state, p.state) {
		return fmt.Errorf("history projection verification failed")
	}
	return nil
}

func (p *contextProjection) expectedItems() []map[string]any {
	var expected []map[string]any
	if len(p.items) > 0 {
		expected = make([]map[string]any, len(p.items))
	}
	edits := make(map[[2]string]string, len(p.edits))
	for _, edit := range p.edits {
		edits[[2]string{edit.turn, edit.item}] = edit.after
	}
	for i, row := range p.items {
		expected[i] = make(map[string]any, len(row))
		for key, value := range row {
			expected[i][key] = value
		}
		turn, _ := row["turn_id"].(string)
		item, _ := row["item_id"].(string)
		if edited, ok := edits[[2]string{turn, item}]; ok {
			expected[i]["item_json"] = edited
		}
	}
	return expected
}

func contextProjectionHash(items, state []map[string]any) string {
	data, _ := json.Marshal(struct{ Items, State []map[string]any }{items, state})
	return core.RecoveryContextDigest(string(data))
}

func contextCleanupRevision(original []byte, p *contextProjection) string {
	projection, _ := json.Marshal(struct{ Items, State []map[string]any }{p.items, p.state})
	return core.RecoveryContextDigest(fmt.Sprintf("%s:%s", core.RecoveryContextDigest(string(original)), core.RecoveryContextDigest(string(projection))))
}
