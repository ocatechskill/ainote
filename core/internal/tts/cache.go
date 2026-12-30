package tts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ainote/ainote/core/internal/ipc"
)

// DefaultMaxCacheBytes is the default TTS cache size cap (200 MB).
const DefaultMaxCacheBytes int64 = 200 << 20

// DefaultReadChunkBytes is the default chunk size for assets.readChunk.
const DefaultReadChunkBytes int64 = 256 << 10

// MaxReadChunkBytes is the largest chunk assets.readChunk will return.
const MaxReadChunkBytes int64 = 1 << 20

// ErrAssetNotFound is returned when a cached asset does not exist.
var ErrAssetNotFound = errors.New("asset not found")

// AssetMeta is the cache metadata stored alongside an audio asset. It
// deliberately contains no provider URL, API key, or request text.
type AssetMeta struct {
	ID        string `json:"id"`
	MimeType  string `json:"mimeType"`
	Ext       string `json:"ext"`
	Format    string `json:"format"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	CreatedAt string `json:"createdAt"`
}

// Chunk is a slice of an asset returned by ReadChunk.
type Chunk struct {
	AssetID    string `json:"assetId"`
	MimeType   string `json:"mimeType"`
	Data       []byte `json:"-"`
	Offset     int64  `json:"offset"`
	Length     int    `json:"length"`
	NextOffset int64  `json:"nextOffset"`
	EOF        bool   `json:"eof"`
	TotalBytes int64  `json:"totalBytes"`
}

// Cache is a content-addressed audio asset store in the local cache dir.
type Cache struct {
	mu       sync.Mutex
	dir      string
	maxBytes int64
}

// NewCache creates a cache rooted at dir (created if missing) and runs a
// startup cleanup of temp/orphan files and eviction over the size cap.
func NewCache(dir string) (*Cache, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("tts cache dir is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create tts cache dir: %w", err)
	}
	c := &Cache{dir: dir, maxBytes: DefaultMaxCacheBytes}
	if err := c.Cleanup(); err != nil {
		return nil, err
	}
	return c, nil
}

// Dir returns the cache directory.
func (c *Cache) Dir() string { return c.dir }

// SetMaxBytes changes the cache size cap (used by tests and settings).
func (c *Cache) SetMaxBytes(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > 0 {
		c.maxBytes = n
	}
}

// IsValidAssetID reports whether id is a well-formed lowercase hex asset id.
func IsValidAssetID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, r := range id {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func (c *Cache) assetPath(id, ext string) string {
	return filepath.Join(c.dir, id+"."+ext)
}

func (c *Cache) metaPath(id string) string {
	return filepath.Join(c.dir, id+".json")
}

// Put stores audio bytes under id. If an asset with the same id and size
// already exists, it is reused without rewriting.
func (c *Cache) Put(id string, audio []byte, mimeType, ext, format string) (AssetMeta, error) {
	if !IsValidAssetID(id) {
		return AssetMeta{}, ipc.Err(ipc.CodeBadRequest, "invalid asset id")
	}
	if ext == "" {
		_, ext = AudioMetaForFormat(format)
	}
	if len(audio) == 0 {
		return AssetMeta{}, ipc.Err(ipc.CodeBadRequest, "audio is empty")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if meta, err := c.statLocked(id); err == nil {
		if meta.Bytes == int64(len(audio)) {
			if _, serr := os.Stat(c.assetPath(id, meta.Ext)); serr == nil {
				return meta, nil
			}
		}
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	meta := AssetMeta{
		ID:        id,
		MimeType:  mimeType,
		Ext:       ext,
		Format:    format,
		Bytes:     int64(len(audio)),
		SHA256:    id,
		CreatedAt: now,
	}

	if err := c.writeFileAtomic(c.assetPath(id, ext), audio); err != nil {
		return AssetMeta{}, ipc.Err(ipc.CodeInternal, "write audio asset: "+err.Error())
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return AssetMeta{}, ipc.Err(ipc.CodeInternal, "encode asset metadata")
	}
	if err := c.writeFileAtomic(c.metaPath(id), metaBytes); err != nil {
		_ = os.Remove(c.assetPath(id, ext))
		return AssetMeta{}, ipc.Err(ipc.CodeInternal, "write asset metadata: "+err.Error())
	}

	// Best-effort eviction keeps the cache bounded; failures do not fail Put.
	_ = c.evictLocked()
	return meta, nil
}

func (c *Cache) writeFileAtomic(dst string, data []byte) error {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := dst + ".tmp-" + hex.EncodeToString(suffix)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Stat returns metadata for a cached asset.
func (c *Cache) Stat(id string) (AssetMeta, error) {
	if !IsValidAssetID(id) {
		return AssetMeta{}, ipc.Err(ipc.CodeBadRequest, "invalid asset id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statLocked(id)
}

func (c *Cache) statLocked(id string) (AssetMeta, error) {
	data, err := os.ReadFile(c.metaPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AssetMeta{}, ErrAssetNotFound
		}
		return AssetMeta{}, err
	}
	var meta AssetMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return AssetMeta{}, ErrAssetNotFound
	}
	if meta.ID != id || !IsValidAssetID(meta.ID) || strings.ContainsAny(meta.Ext, `/\`) {
		return AssetMeta{}, ErrAssetNotFound
	}
	if _, err := os.Stat(c.assetPath(id, meta.Ext)); err != nil {
		return AssetMeta{}, ErrAssetNotFound
	}
	return meta, nil
}

// ReadChunk reads up to length bytes starting at offset. A length of 0 uses
// DefaultReadChunkBytes; lengths above MaxReadChunkBytes are clamped.
func (c *Cache) ReadChunk(id string, offset, length int64) (Chunk, error) {
	if offset < 0 {
		return Chunk{}, ipc.Err(ipc.CodeBadRequest, "offset must be non-negative")
	}
	if length < 0 {
		return Chunk{}, ipc.Err(ipc.CodeBadRequest, "length must be non-negative")
	}
	if length == 0 {
		length = DefaultReadChunkBytes
	}
	if length > MaxReadChunkBytes {
		length = MaxReadChunkBytes
	}

	meta, err := c.Stat(id)
	if err != nil {
		if errors.Is(err, ErrAssetNotFound) {
			return Chunk{}, ipc.Err(ipc.CodeNotFound, "asset not found")
		}
		return Chunk{}, err
	}
	if offset > meta.Bytes {
		return Chunk{}, ipc.Err(ipc.CodeBadRequest, "offset is beyond the end of the asset")
	}

	f, err := os.Open(c.assetPath(id, meta.Ext))
	if err != nil {
		return Chunk{}, ipc.Err(ipc.CodeNotFound, "asset file is missing")
	}
	defer f.Close()

	buf := make([]byte, length)
	n, rerr := f.ReadAt(buf, offset)
	if rerr != nil && n == 0 && meta.Bytes > offset {
		return Chunk{}, ipc.Err(ipc.CodeInternal, "read asset chunk: "+rerr.Error())
	}
	buf = buf[:n]
	next := offset + int64(n)
	return Chunk{
		AssetID:    id,
		MimeType:   meta.MimeType,
		Data:       buf,
		Offset:     offset,
		Length:     n,
		NextOffset: next,
		EOF:        next >= meta.Bytes,
		TotalBytes: meta.Bytes,
	}, nil
}

// Export copies a cached asset to destPath. The destination is overwritten.
func (c *Cache) Export(id, destPath string) (int64, error) {
	if strings.TrimSpace(destPath) == "" {
		return 0, ipc.Err(ipc.CodeBadRequest, "path is required")
	}
	meta, err := c.Stat(id)
	if err != nil {
		if errors.Is(err, ErrAssetNotFound) {
			return 0, ipc.Err(ipc.CodeNotFound, "asset not found")
		}
		return 0, err
	}
	data, err := os.ReadFile(c.assetPath(id, meta.Ext))
	if err != nil {
		return 0, ipc.Err(ipc.CodeNotFound, "asset file is missing")
	}
	if err := os.WriteFile(destPath, data, 0o600); err != nil {
		return 0, ipc.Err(ipc.CodeInternal, "write export file: "+err.Error())
	}
	return int64(len(data)), nil
}

// Delete removes a cached asset and its metadata. Missing assets are ignored.
func (c *Cache) Delete(id string) error {
	if !IsValidAssetID(id) {
		return ipc.Err(ipc.CodeBadRequest, "invalid asset id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if meta, err := c.statLocked(id); err == nil {
		_ = os.Remove(c.assetPath(id, meta.Ext))
	}
	if err := os.Remove(c.metaPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ipc.Err(ipc.CodeInternal, "delete asset metadata: "+err.Error())
	}
	return nil
}

// ClearAll removes all cached assets and their metadata.
func (c *Cache) ClearAll() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("read tts cache dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || strings.Contains(e.Name(), ".tmp-") {
			continue
		}
		_ = os.Remove(filepath.Join(c.dir, e.Name()))
	}
	return nil
}

// Cleanup removes leftover temp files, orphaned metadata/asset files, and
// evicts the oldest assets until the cache fits under its size cap.
func (c *Cache) Cleanup() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("read tts cache dir: %w", err)
	}

	metas := map[string]AssetMeta{}
	assets := map[string][]string{} // id -> file names
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(c.dir, name)
		if strings.Contains(name, ".tmp-") {
			_ = os.Remove(full)
			continue
		}
		if strings.HasSuffix(name, ".json") {
			id := strings.TrimSuffix(name, ".json")
			if !IsValidAssetID(id) {
				_ = os.Remove(full)
				continue
			}
			data, rerr := os.ReadFile(full)
			if rerr != nil {
				continue
			}
			var meta AssetMeta
			if json.Unmarshal(data, &meta) != nil || meta.ID != id || strings.ContainsAny(meta.Ext, `/\`) {
				_ = os.Remove(full)
				continue
			}
			metas[id] = meta
			continue
		}
		if i := strings.LastIndex(name, "."); i > 0 {
			id := name[:i]
			if IsValidAssetID(id) {
				assets[id] = append(assets[id], name)
			}
		}
	}

	// Remove metadata without a matching asset, and assets without metadata
	// (content-addressed files are always paired with metadata).
	for id, meta := range metas {
		assetName := id + "." + meta.Ext
		found := false
		for _, n := range assets[id] {
			if n == assetName {
				found = true
			} else {
				_ = os.Remove(filepath.Join(c.dir, n))
			}
		}
		if !found {
			_ = os.Remove(c.metaPath(id))
			delete(metas, id)
		}
	}
	for id, names := range assets {
		if _, ok := metas[id]; !ok {
			for _, n := range names {
				_ = os.Remove(filepath.Join(c.dir, n))
			}
		}
	}

	return c.evictLocked()
}

// evictLocked removes the least-recently-created assets until the total size
// is within maxBytes. The caller must hold c.mu.
func (c *Cache) evictLocked() error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	var metas []AssetMeta
	var total int64
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.Contains(name, ".tmp-") {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(c.dir, name))
		if rerr != nil {
			continue
		}
		var meta AssetMeta
		if json.Unmarshal(data, &meta) != nil || !IsValidAssetID(meta.ID) || strings.ContainsAny(meta.Ext, `/\`) {
			continue
		}
		if _, serr := os.Stat(c.assetPath(meta.ID, meta.Ext)); serr != nil {
			continue
		}
		metas = append(metas, meta)
		total += meta.Bytes
	}
	if total <= c.maxBytes {
		return nil
	}
	sort.Slice(metas, func(i, j int) bool {
		if metas[i].CreatedAt == metas[j].CreatedAt {
			return metas[i].ID < metas[j].ID
		}
		return metas[i].CreatedAt < metas[j].CreatedAt
	})
	for _, meta := range metas {
		if total <= c.maxBytes {
			break
		}
		_ = os.Remove(c.assetPath(meta.ID, meta.Ext))
		_ = os.Remove(c.metaPath(meta.ID))
		total -= meta.Bytes
	}
	return nil
}
