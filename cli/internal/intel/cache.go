package intel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type cacheMeta struct {
	ETag      string    `json:"etag,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DefaultCacheDir returns the cache directory honoring ASHLINE_CACHE_DIR.
func DefaultCacheDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("ASHLINE_CACHE_DIR")); env != "" {
		return env, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ashline"), nil
}

func readCache(cacheDir string) (*Pack, cacheMeta, bool) {
	if cacheDir == "" {
		return nil, cacheMeta{}, false
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, cacheFileName))
	if err != nil {
		return nil, cacheMeta{}, false
	}
	pack, err := Parse(data)
	if err != nil {
		return nil, cacheMeta{}, false
	}

	var meta cacheMeta
	if metaBytes, err := os.ReadFile(filepath.Join(cacheDir, metaFileName)); err == nil {
		_ = json.Unmarshal(metaBytes, &meta)
	}
	return pack, meta, true
}

func writeCacheMeta(cacheDir string, meta cacheMeta) {
	if cacheDir == "" {
		return
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return
	}
	_ = writeFileAtomic(filepath.Join(cacheDir, metaFileName), metaBytes)
}

func writeCacheAtomic(cacheDir string, data []byte, meta cacheMeta) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(cacheDir, cacheFileName), data); err != nil {
		return err
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(cacheDir, metaFileName), metaBytes)
}

func writeFileAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ashline-intel-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return err
	}
	return nil
}
