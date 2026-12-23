package intel

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	//go:embed snapshot.v1.json
	embeddedSnapshot []byte

	embeddedOnce sync.Once
	embeddedPack *Pack
	embeddedErr  error
)

// Result contains the loaded pack and its origin.
type Result struct {
	Pack   *Pack
	Source Source
}

// Options configures intel pack loading and caching behavior.
type Options struct {
	// FilePath strictly loads a local JSON file with zero network access.
	FilePath string
	// URL overrides the default pull-only URL (also respects ASHLINE_INTEL_URL).
	URL string
	// CacheDir overrides the cache directory (defaults to $ASHLINE_CACHE_DIR or os.UserCacheDir()/ashline).
	CacheDir string
	// Offline disables all network requests, preferring cache over embedded.
	Offline bool
	// Refresh bypasses cache freshness TTL and checks upstream.
	Refresh bool
	// TTL overrides DefaultTTL when > 0.
	TTL time.Duration
	// Timeout overrides DefaultTimeout when > 0.
	Timeout time.Duration
	// HTTPClient optionally supplies a custom HTTP client (primarily for tests).
	HTTPClient *http.Client
	// Now optionally supplies the current clock (primarily for tests).
	Now func() time.Time
	// Stderr receives a single concise warning line on pull/validation fallback.
	Stderr io.Writer
}

type loadedPack struct {
	*Pack
	rawJSON []byte
}

// Embedded returns the validated intelligence pack built into the CLI binary.
func Embedded() *Pack {
	embeddedOnce.Do(func() {
		embeddedPack, embeddedErr = Parse(embeddedSnapshot)
	})
	if embeddedErr != nil {
		panic(fmt.Sprintf("ashline: invalid embedded intel snapshot: %v", embeddedErr))
	}
	return embeddedPack
}

// Load resolves the model intelligence pack following the fail-open priority:
//  1. Explicit FilePath (--intel): strict local load, zero network.
//  2. Fresh valid cache (age < TTL and !Refresh): return cached, zero network.
//  3. Offline (--offline): return stale valid cache if present, else embedded.
//  4. Single pull-only HTTP GET with ETag support; fallback to stale cache or embedded on error.
func Load(opts Options) (*Result, error) {
	if opts.FilePath != "" {
		data, err := os.ReadFile(opts.FilePath)
		if err != nil {
			return nil, fmt.Errorf("failed to read intel file %q: %w", opts.FilePath, err)
		}
		pack, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("invalid intel file %q: %w", opts.FilePath, err)
		}
		return &Result{Pack: pack, Source: SourceFile}, nil
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}

	cacheDir := opts.CacheDir
	if cacheDir == "" {
		if dir, err := DefaultCacheDir(); err == nil {
			cacheDir = dir
		}
	}

	cachedPack, meta, hasCached := readCache(cacheDir)

	if !opts.Refresh && hasCached && !meta.UpdatedAt.IsZero() {
		age := now.Sub(meta.UpdatedAt)
		if age >= 0 && age < ttl {
			return &Result{Pack: cachedPack, Source: SourceCached}, nil
		}
	}

	if opts.Offline {
		if hasCached {
			return &Result{Pack: cachedPack, Source: SourceCached}, nil
		}
		return &Result{Pack: Embedded(), Source: SourceEmbedded}, nil
	}

	url := strings.TrimSpace(opts.URL)
	if url == "" {
		url = strings.TrimSpace(os.Getenv("ASHLINE_INTEL_URL"))
	}
	if url == "" {
		url = DefaultURL
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}

	etag := ""
	if hasCached {
		etag = meta.ETag
	}

	pack, newETag, notModified, pullErr := pull(url, etag, timeout, client)
	if pullErr != nil {
		fallback := SourceEmbedded
		resultPack := Embedded()
		if hasCached {
			fallback = SourceCached
			resultPack = cachedPack
		}
		warnFallback(opts.Stderr, pullErr, fallback)
		return &Result{Pack: resultPack, Source: fallback}, nil
	}

	if notModified {
		if hasCached {
			writeCacheMeta(cacheDir, cacheMeta{ETag: meta.ETag, UpdatedAt: now})
			return &Result{Pack: cachedPack, Source: SourceCached}, nil
		}
		warnFallback(opts.Stderr, errors.New("unexpected 304 Not Modified without local cache"), SourceEmbedded)
		return &Result{Pack: Embedded(), Source: SourceEmbedded}, nil
	}

	if cacheDir != "" {
		_ = writeCacheAtomic(cacheDir, pack.rawJSON, cacheMeta{ETag: newETag, UpdatedAt: now})
	}
	return &Result{Pack: pack.Pack, Source: SourcePulled}, nil
}

func pull(url, etag string, timeout time.Duration, client *http.Client) (*loadedPack, string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", false, fmt.Errorf("invalid intel URL: %w", err)
	}
	req.Header.Set("User-Agent", UserAgent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, fmt.Errorf("intel fetch failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, "", true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, fmt.Errorf("intel fetch returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, "", false, fmt.Errorf("failed to read intel response: %w", err)
	}
	if len(body) > MaxResponseBytes {
		return nil, "", false, fmt.Errorf("intel response exceeded %d byte limit", MaxResponseBytes)
	}

	pack, err := Parse(body)
	if err != nil {
		return nil, "", false, fmt.Errorf("invalid intel pack from upstream: %w", err)
	}

	return &loadedPack{Pack: pack, rawJSON: body}, resp.Header.Get("ETag"), false, nil
}

func warnFallback(w io.Writer, err error, fallback Source) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "ashline: warning: %v; using %s intel pack\n", err, fallback)
}
