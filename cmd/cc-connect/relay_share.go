package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayFileCall func(string, string, any) ([]byte, error)
type relayPaths []string

func (p *relayPaths) String() string     { return strings.Join(*p, ", ") }
func (p *relayPaths) Set(v string) error { *p = append(*p, v); return nil }

func runRelayShare(args []string, out, diagnostics io.Writer, call relayFileCall) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(out, `Usage: cc-connect relay share <operation> [options]

Operations: targets, discover, capabilities, list, stat, open, info, read,
            lines, grep, search, manifest, manifest-get
Use targets to discover exact project@instance names in this chat.
Use discover --to PROJECT@INSTANCE to list authorized share names.

Options:
  --to PROJECT@INSTANCE --share NAME --path RELATIVE
  --file-id ID              Reuse an immutable file handle (info/read/lines/grep)
  --output -|NEW_FILE       Read to stdout without a local file, or a new file
  --offset N --length N     Byte range; length omitted reads through EOF
  --start-line N --end-line N   1-based inclusive lines; end omitted reads to EOF
  --query TEXT              Literal UTF-8 search for grep
  --path RELATIVE           Repeat for a manifest (at most 32 explicit files)
  --manifest-id ID          Retrieve a fixed manifest with manifest-get
  --file-index N            Resume directory search at next_file (0-based)
  --from PROJECT --session-key KEY --data-dir DIR

open returns id, size, sha256 and expires. Handles last 30 minutes, without
sliding renewal. read diagnostics go to stderr; stdout contains only bytes.
The provider stores a fixed snapshot; stdout avoids a receiver output file.
lines/grep return JSON with line numbers and next_line for bounded pagination.
manifest creates fixed captured files, not an atomic filesystem snapshot.
search --path DIR --query TEXT searches up to 32 immediate regular files.
Resume search with --manifest-id, --file-index next_file and --start-line next_line.
Subdirectories are not searched recursively; skipped text files are reported.
API: POST /relay/files on the protected local socket. Fields use operation,
target and file_id (not action, to or id). See docs/relay-files-api.md.`)
		return err
	}
	op := args[0]
	ops := map[string]string{"targets": "targets", "discover": "share_discover", "capabilities": "share_capabilities", "list": "share_list", "stat": "share_stat", "open": "share_open", "info": "share_info", "read": "share_read", "lines": "share_lines", "grep": "share_grep", "search": "share_search", "manifest": "share_manifest", "manifest-get": "share_manifest_get"}
	wireOp, ok := ops[op]
	if !ok {
		return errors.New("unknown share operation; run relay share --help")
	}
	fs := flag.NewFlagSet("relay share "+op, flag.ContinueOnError)
	fs.SetOutput(diagnostics)
	target := fs.String("to", "", "Exact bound project@instance")
	share := fs.String("share", "", "Authorized share name")
	var paths relayPaths
	fs.Var(&paths, "path", "Relative file path (repeat for manifest)")
	id := fs.String("file-id", "", "Existing immutable file handle")
	manifestID := fs.String("manifest-id", "", "Existing manifest handle")
	output := fs.String("output", "", "- for stdout or a new output file")
	offset := fs.Int64("offset", 0, "Byte offset")
	length := fs.Int64("length", -1, "Byte length (omitted: through EOF)")
	start := fs.Int("start-line", 1, "First line, inclusive")
	fileIndex := fs.Int("file-index", 0, "Directory search file index, zero-based")
	end := fs.Int("end-line", 0, "Last line, inclusive (0: EOF)")
	query := fs.String("query", "", "Literal search text")
	project := fs.String("from", os.Getenv("CC_PROJECT"), "Source project")
	session := fs.String("session-key", os.Getenv("CC_SESSION_KEY"), "Source session")
	dir := fs.String("data-dir", "", "Daemon data directory")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments; use --path or --query")
	}
	if *project == "" || *session == "" {
		return errors.New("source project and session are required")
	}
	if op != "targets" && *target == "" {
		return errors.New("--to PROJECT@INSTANCE is required; discover names with relay share targets")
	}
	if op != "targets" && op != "discover" && op != "capabilities" && *share == "" {
		return errors.New("--share is required; list allowed shares with relay share discover --to PROJECT@INSTANCE")
	}
	if len(paths) > 1 && op != "manifest" {
		return errors.New("only manifest accepts repeated --path")
	}
	if op == "manifest" && len(paths) == 0 {
		return errors.New("manifest requires explicit --path values")
	}
	if op == "manifest-get" || op == "search" {
		*id = *manifestID
	}
	if (op == "manifest-get" || op == "info") && *id == "" {
		return errors.New("an existing file-id or manifest-id is required")
	}
	if (op == "grep" || op == "search") && *query == "" {
		return errors.New("grep/search requires --query")
	}
	if *offset < 0 || *length < -1 || *length > relayfiles.MaxFile {
		return errors.New("invalid byte range")
	}
	path := "."
	if len(paths) != 0 {
		path = paths[0]
	}
	req := map[string]any{"operation": wireOp, "project": *project, "session_key": *session, "target": *target, "share": *share, "path": path, "file_id": *id}
	if op == "manifest" {
		req["paths"] = []string(paths)
	}
	if op == "lines" || op == "grep" || op == "search" {
		req["start_line"], req["end_line"], req["query"] = *start, *end, *query
	}
	if op == "search" {
		req["file_index"] = *fileIndex
	}
	if op != "read" {
		data, err := call(*dir, "/relay/files", req)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	if *output == "" {
		return errors.New("read requires --output - (stdout) or --output NEW_FILE")
	}
	if *output != "-" {
		if _, err := os.Lstat(*output); err == nil {
			return errors.New("output already exists; choose a new path or --output -")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return readRelayShare(*dir, req, *id, *offset, *length, *output, out, diagnostics, call)
}

func readRelayShare(dir string, req map[string]any, id string, offset, length int64, output string, out, diagnostics io.Writer, call relayFileCall) error {
	req["operation"] = "share_capabilities"
	b, err := call(dir, "/relay/files", req)
	if err != nil {
		return fmt.Errorf("range-read capability unavailable: %w; check read authorization and receiver version", err)
	}
	var capability struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(b, &capability) != nil || capability.Version < 1 {
		return errors.New("receiver does not support checked range reads; upgrade it first")
	}
	req["operation"] = "share_open"
	if id != "" {
		req["operation"] = "share_info"
	}
	b, err = call(dir, "/relay/files", req)
	if err != nil {
		return err
	}
	var meta struct {
		relaytask.File
		Expires time.Time `json:"expires"`
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return err
	}
	if meta.ID == "" || meta.Size < 0 || meta.Size > relayfiles.MaxFile || offset > meta.Size {
		return errors.New("invalid snapshot metadata or byte offset")
	}
	if length < 0 {
		length = meta.Size - offset
	}
	if length > meta.Size-offset {
		return errors.New("requested byte range extends beyond EOF")
	}
	_, _ = fmt.Fprintf(diagnostics, "Snapshot %s size=%d sha256=%s expires=%s; requested offset=%d length=%d\n", meta.ID, meta.Size, meta.SHA256, meta.Expires.Format(time.RFC3339), offset, length)
	req["operation"], req["file_id"] = "share_read", meta.ID
	var data bytes.Buffer
	for int64(data.Len()) < length {
		n := min(int64(relayfiles.ChunkSize), length-int64(data.Len()))
		req["offset"], req["length"] = offset+int64(data.Len()), n
		b, err = call(dir, "/relay/files", req)
		if err != nil {
			return fmt.Errorf("read interrupted: %w; no output emitted; retry --file-id %s --offset %d --length %d before expiry", err, meta.ID, offset, length)
		}
		var chunk []byte
		if err := json.Unmarshal(b, &chunk); err != nil {
			return err
		}
		if int64(len(chunk)) != n {
			return errors.New("invalid share chunk length; no output emitted")
		}
		data.Write(chunk)
	}
	sum := sha256.Sum256(data.Bytes())
	digest := hex.EncodeToString(sum[:])
	if offset == 0 && length == meta.Size && digest != meta.SHA256 {
		return errors.New("full-file SHA-256 mismatch; no output emitted")
	}
	_, _ = fmt.Fprintf(diagnostics, "Range sha256=%s; full_file_verified=%t\n", digest, offset == 0 && length == meta.Size)
	if output == "-" {
		_, err = out.Write(data.Bytes())
		return err
	}
	if err := writeRelayOutput(output, data.Bytes()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(diagnostics, "Saved:", output)
	return err
}
