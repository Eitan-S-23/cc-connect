package core

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"sync"
)

// A runtime keeps only a SHA-256 state, not a second copy of its conversation.
// Final cleanup independently checks every recorded prefix against settled data.
type RetryHistoryCaptureCache struct {
	mu              sync.Mutex
	info            os.FileInfo
	thread, store   string
	offset          int64
	hash            hash.Hash
	buffer          []byte
	lastHashedBytes int64
}

type retryCaptureReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r retryCaptureReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(data)
}

func (cache *RetryHistoryCaptureCache) Capture(ctx context.Context, file *os.File, id, prompt, store string, limit int64) (RetryHistoryCheckpoint, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return RetryHistoryCheckpoint{}, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return RetryHistoryCheckpoint{}, fmt.Errorf("native retry checkpoint size/type is not settled")
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil || last[0] != '\n' {
		return RetryHistoryCheckpoint{}, fmt.Errorf("native retry checkpoint does not end at a record boundary")
	}
	h := sha256.New()
	start := int64(0)
	if cache.hash != nil && cache.thread == id && cache.store == store && cache.offset <= info.Size() && os.SameFile(cache.info, info) {
		state, err := cache.hash.(encoding.BinaryMarshaler).MarshalBinary()
		if err != nil {
			return RetryHistoryCheckpoint{}, err
		}
		if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(state); err != nil {
			return RetryHistoryCheckpoint{}, err
		}
		start = cache.offset
	}
	reader := retryCaptureReader{ctx, io.NewSectionReader(file, start, info.Size()-start)}
	if len(cache.buffer) == 0 {
		cache.buffer = make([]byte, 32*1024)
	}
	count, err := io.CopyBuffer(h, reader, cache.buffer)
	if err != nil {
		return RetryHistoryCheckpoint{}, err
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return RetryHistoryCheckpoint{}, fmt.Errorf("native retry history changed during checkpoint capture")
	}
	cache.info, cache.thread, cache.store, cache.offset, cache.hash = info, id, store, info.Size(), h
	cache.lastHashedBytes = count
	return RetryHistoryCheckpoint{ThreadID: id, Offset: info.Size(), PrefixDigest: hex.EncodeToString(h.Sum(nil)), PromptDigest: RecoveryContextDigest(prompt), StoreDigest: store}, nil
}
