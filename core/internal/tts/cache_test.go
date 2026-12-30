package tts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
)

func assetID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func TestCachePutStatReadChunkExportDelete(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	id := assetID("asset-1")
	audio := []byte("0123456789")

	meta, err := c.Put(id, audio, "audio/wav", "wav", "wav")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if meta.ID != id || meta.Bytes != 10 || meta.MimeType != "audio/wav" || meta.Ext != "wav" || meta.Format != "wav" || meta.SHA256 != id {
		t.Errorf("meta = %+v", meta)
	}
	if meta.CreatedAt == "" {
		t.Error("CreatedAt is empty")
	}

	// Metadata file must not contain provider URLs, secrets, or request text.
	rawMeta, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawMeta, &decoded); err != nil {
		t.Fatalf("meta json: %v", err)
	}
	allowed := map[string]bool{"id": true, "mimeType": true, "ext": true, "format": true, "bytes": true, "sha256": true, "createdAt": true}
	for k := range decoded {
		if !allowed[k] {
			t.Errorf("unexpected metadata key %q", k)
		}
	}
	if strings.Contains(string(rawMeta), "http") || strings.Contains(string(rawMeta), "sk-") {
		t.Errorf("metadata contains forbidden data: %s", rawMeta)
	}

	stat, err := c.Stat(id)
	if err != nil || stat.ID != id || stat.Bytes != 10 {
		t.Fatalf("Stat: %+v, %v", stat, err)
	}

	// First chunk.
	ch, err := c.ReadChunk(id, 0, 4)
	if err != nil {
		t.Fatalf("ReadChunk 0: %v", err)
	}
	if string(ch.Data) != "0123" || ch.Offset != 0 || ch.Length != 4 || ch.NextOffset != 4 || ch.EOF || ch.TotalBytes != 10 || ch.MimeType != "audio/wav" || ch.AssetID != id {
		t.Errorf("chunk0 = %+v data=%q", ch, ch.Data)
	}

	// Final chunk with a length beyond the end.
	ch, err = c.ReadChunk(id, 4, 100)
	if err != nil {
		t.Fatalf("ReadChunk 4: %v", err)
	}
	if string(ch.Data) != "456789" || ch.NextOffset != 10 || !ch.EOF || ch.Length != 6 {
		t.Errorf("chunk1 = %+v data=%q", ch, ch.Data)
	}

	// Exactly at EOF returns an empty final chunk.
	ch, err = c.ReadChunk(id, 10, 4)
	if err != nil {
		t.Fatalf("ReadChunk at EOF: %v", err)
	}
	if len(ch.Data) != 0 || !ch.EOF || ch.NextOffset != 10 {
		t.Errorf("chunk EOF = %+v", ch)
	}

	// Offset past the end is rejected.
	if _, err := c.ReadChunk(id, 11, 4); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("offset past end: %v", err)
	}
	// Negative offset/length are rejected.
	if _, err := c.ReadChunk(id, -1, 4); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("negative offset: %v", err)
	}
	if _, err := c.ReadChunk(id, 0, -1); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("negative length: %v", err)
	}

	// Export copies the exact bytes.
	dest := filepath.Join(t.TempDir(), "out.wav")
	n, err := c.Export(id, dest)
	if err != nil || n != 10 {
		t.Fatalf("Export: n=%d err=%v", n, err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, audio) {
		t.Errorf("exported bytes = %q", got)
	}
	if _, err := c.Export(id, ""); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("empty export path: %v", err)
	}

	// Delete removes asset + metadata and is idempotent.
	if err := c.Delete(id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, id+".wav")); !os.IsNotExist(err) {
		t.Errorf("asset file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, id+".json")); !os.IsNotExist(err) {
		t.Errorf("metadata file still exists: %v", err)
	}
	if _, err := c.Stat(id); !errors.Is(err, ErrAssetNotFound) {
		t.Errorf("Stat after delete = %v", err)
	}
	if err := c.Delete(id); err != nil {
		t.Errorf("second Delete: %v", err)
	}
	if _, err := c.Export(id, dest); err == nil || ipcCode(t, err) != ipc.CodeNotFound {
		t.Errorf("Export after delete: %v", err)
	}
}

func TestCachePutIsIdempotent(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	id := assetID("same")
	audio := []byte("same-audio")
	first, err := c.Put(id, audio, "audio/mpeg", "mp3", "mp3")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := c.Put(id, audio, "audio/mpeg", "mp3", "mp3")
	if err != nil {
		t.Fatalf("Put 2: %v", err)
	}
	if first.CreatedAt != second.CreatedAt {
		t.Errorf("expected existing asset to be reused: %q vs %q", first.CreatedAt, second.CreatedAt)
	}
}

func TestCacheRejectsInvalidIDsAndInputs(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	bad := []string{"", "abc", strings.Repeat("g", 64), strings.Repeat("A", 64), "../" + strings.Repeat("a", 61), strings.Repeat("a", 63)}
	for _, id := range bad {
		if IsValidAssetID(id) {
			t.Errorf("IsValidAssetID(%q) = true", id)
		}
		if _, err := c.Stat(id); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
			t.Errorf("Stat(%q): %v", id, err)
		}
		if _, err := c.ReadChunk(id, 0, 1); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
			t.Errorf("ReadChunk(%q): %v", id, err)
		}
		if _, err := c.Put(id, []byte("x"), "audio/mpeg", "mp3", "mp3"); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
			t.Errorf("Put(%q): %v", id, err)
		}
		if err := c.Delete(id); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
			t.Errorf("Delete(%q): %v", id, err)
		}
	}
	if _, err := c.Put(assetID("empty"), nil, "audio/mpeg", "mp3", "mp3"); err == nil || ipcCode(t, err) != ipc.CodeBadRequest {
		t.Errorf("empty audio Put: %v", err)
	}
}

func TestCacheReadChunkClampsLength(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	id := assetID("big")
	data := bytes.Repeat([]byte("b"), int(MaxReadChunkBytes)+1024)
	if _, err := c.Put(id, data, "audio/mpeg", "mp3", "mp3"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	ch, err := c.ReadChunk(id, 0, MaxReadChunkBytes*4)
	if err != nil {
		t.Fatalf("ReadChunk: %v", err)
	}
	if int64(len(ch.Data)) != MaxReadChunkBytes || ch.EOF || ch.NextOffset != MaxReadChunkBytes {
		t.Errorf("clamped chunk: len=%d eof=%v next=%d", len(ch.Data), ch.EOF, ch.NextOffset)
	}
	// Default length (0) is DefaultReadChunkBytes.
	ch, err = c.ReadChunk(id, 0, 0)
	if err != nil {
		t.Fatalf("ReadChunk default: %v", err)
	}
	if int64(len(ch.Data)) != DefaultReadChunkBytes {
		t.Errorf("default chunk len = %d", len(ch.Data))
	}
}

func TestCacheCleanupRemovesTempAndOrphans(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	keepID := assetID("keep")
	if _, err := c.Put(keepID, []byte("keep-me"), "audio/mpeg", "mp3", "mp3"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Leftover temp files, orphan metadata, orphan asset, and junk json.
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write(assetID("tmp")+".mp3.tmp-abc123", "partial")
	write("junk.json", "{not valid")
	write(assetID("nonhex")+".json", "{}")
	orphanMeta := assetID("orphan-meta")
	write(orphanMeta+".json", `{"id":"`+orphanMeta+`","mimeType":"audio/mpeg","ext":"mp3","format":"mp3","bytes":3,"sha256":"`+orphanMeta+`","createdAt":"2026-01-01T00:00:00Z"}`)
	orphanAsset := assetID("orphan-asset")
	write(orphanAsset+".mp3", "orphan-audio")

	if err := c.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}

	entries, _ := os.ReadDir(dir)
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	for _, gone := range []string{
		assetID("tmp") + ".mp3.tmp-abc123",
		"junk.json",
		orphanMeta + ".json",
		orphanAsset + ".mp3",
	} {
		if names[gone] {
			t.Errorf("Cleanup did not remove %s", gone)
		}
	}
	if !names[keepID+".mp3"] || !names[keepID+".json"] {
		t.Errorf("Cleanup removed a valid asset: %v", names)
	}
}

func TestCacheEvictsOldestOverSizeCap(t *testing.T) {
	c, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	c.SetMaxBytes(100)

	ids := make([]string, 0, 3)
	for i, seed := range []string{"oldest", "middle", "newest"} {
		id := assetID(seed)
		ids = append(ids, id)
		if _, err := c.Put(id, bytes.Repeat([]byte{byte('a' + i)}, 50), "audio/mpeg", "mp3", "mp3"); err != nil {
			t.Fatalf("Put %s: %v", seed, err)
		}
		// Ensure distinct CreatedAt timestamps.
		time.Sleep(3 * time.Millisecond)
	}

	// 150 bytes total with a 100 byte cap: the oldest must have been evicted.
	if _, err := c.Stat(ids[0]); !errors.Is(err, ErrAssetNotFound) {
		t.Errorf("oldest asset should be evicted, got %v", err)
	}
	if _, err := c.Stat(ids[1]); err != nil {
		t.Errorf("middle asset should remain: %v", err)
	}
	if _, err := c.Stat(ids[2]); err != nil {
		t.Errorf("newest asset should remain: %v", err)
	}

	entries, _ := os.ReadDir(c.Dir())
	count := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			count++
		}
	}
	if count != 2 {
		t.Errorf("metadata count = %d, want 2", count)
	}
}
