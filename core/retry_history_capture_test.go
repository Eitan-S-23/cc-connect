package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetryHistoryCaptureHashesOnlyNewTail(t *testing.T) {
	name := filepath.Join(t.TempDir(), "native.jsonl")
	first := strings.Repeat("{\"existing\":true}\n", 50000)
	if err := os.WriteFile(name, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(name, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var cache RetryHistoryCaptureCache
	cp, err := cache.Capture(context.Background(), file, "thread", "request", "store", 128<<20)
	if err != nil || cp.PrefixDigest != RecoveryContextDigest(first) || cache.lastHashedBytes != int64(len(first)) {
		t.Fatal("initial checkpoint", cp, err)
	}
	tail := "{\"new\":true}\n"
	if _, err := file.WriteAt([]byte(tail), int64(len(first))); err != nil {
		t.Fatal(err)
	}
	second, err := cache.Capture(context.Background(), file, "thread", "request", "store", 128<<20)
	if err != nil || cache.lastHashedBytes != int64(len(tail)) || second.PrefixDigest != RecoveryContextDigest(first+tail) {
		t.Fatal("full prefix was reread or tail hash is wrong", cache.lastHashedBytes, err)
	}
	if err := ValidateRetryHistoryCheckpoint([]byte(first+tail), "thread", second); err != nil {
		t.Fatal(err)
	}
}

func TestRetryHistoryCaptureChangedPrefixCannotBecomeCleanupProof(t *testing.T) {
	name := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(name, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(name, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var cache RetryHistoryCaptureCache
	if _, err := cache.Capture(context.Background(), file, "thread", "request", "store", 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("replaced\nnew\n"), 0); err != nil {
		t.Fatal(err)
	}
	cp, err := cache.Capture(context.Background(), file, "thread", "request", "store", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if ValidateRetryHistoryCheckpoint([]byte("replaced\nnew\n"), "thread", cp) == nil {
		t.Fatal("an in-place prefix rewrite became trusted cleanup evidence")
	}
}

func TestRetryHistoryCaptureResetsChangedIdentityAndRejectsUnsettledInput(t *testing.T) {
	name := filepath.Join(t.TempDir(), "native.jsonl")
	if err := os.WriteFile(name, []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(name, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var cache RetryHistoryCaptureCache
	if _, err := cache.Capture(context.Background(), file, "first", "request", "store", 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Capture(context.Background(), file, "second", "request", "store", 1<<20); err != nil || cache.lastHashedBytes != 8 {
		t.Fatal("thread identity was not reset", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.Capture(ctx, file, "second", "request", "store", 1<<20); err == nil {
		t.Fatal("canceled capture was accepted")
	}
	if _, err := file.WriteAt([]byte("partial"), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Capture(context.Background(), file, "second", "request", "store", 1<<20); err == nil {
		t.Fatal("unfinished native record was accepted")
	}
}

func TestRetryHistoryValidatesOrderedPrefixesInOnePass(t *testing.T) {
	data := []byte("first\nsecond\nsuccess\n")
	request := RetryHistoryRequest{NativeTerminal: true}
	for _, prefix := range []int{6, 13} {
		request.Failed = append(request.Failed, NewRetryHistoryCheckpoint(data[:prefix], "thread", "request"))
	}
	request.Succeeded = NewRetryHistoryCheckpoint(data, "thread", "request")
	if err := ValidateRetryHistoryRequest(data, "thread", request); err != nil {
		t.Fatal(err)
	}
	request.Failed[1].PrefixDigest = strings.Repeat("f", 64)
	if ValidateRetryHistoryRequest(data, "thread", request) == nil {
		t.Fatal("invalid incremental prefix accepted")
	}
}

func BenchmarkRetryHistoryCaptureAppend(b *testing.B) {
	file, err := os.Create(filepath.Join(b.TempDir(), "native.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(strings.Repeat("existing\n", 100000)); err != nil {
		b.Fatal(err)
	}
	var cache RetryHistoryCaptureCache
	if _, err := cache.Capture(context.Background(), file, "thread", "request", "store", 128<<20); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := file.WriteString("next\n"); err != nil {
			b.Fatal(err)
		}
		if _, err := cache.Capture(context.Background(), file, "thread", "request", "store", 128<<20); err != nil {
			b.Fatal(err)
		}
	}
}
