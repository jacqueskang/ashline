// Package intel loads, validates, caches, and queries versioned pull-only
// Ashline model intelligence packs conforming to schema/intel.v1.json.
package intel

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// SchemaVersionV1 is the only supported intelligence pack schema version.
	SchemaVersionV1 = "1"
	// CurrencyUSD is the only supported currency in schema v1.
	CurrencyUSD = "USD"
	// DefaultURL is the default pull-only location for the latest v1 pack.
	DefaultURL = "https://raw.githubusercontent.com/jacqueskang/ashline/main/intel/models.v1.json"
	// DefaultTTL is the local cache freshness duration before checking upstream.
	DefaultTTL = 24 * time.Hour
	// DefaultTimeout is the maximum duration for a single pull request.
	DefaultTimeout = 3 * time.Second
	// MaxResponseBytes bounds the maximum accepted HTTP response body (2 MiB).
	MaxResponseBytes = 2 << 20
	// UserAgent is the generic User-Agent sent on pull-only requests.
	UserAgent = "ashline-cli/0.1.2"

	cacheFileName = "intel.v1.json"
	metaFileName  = "intel.v1.meta.json"
)

// Source identifies where the loaded intelligence pack originated.
type Source string

const (
	SourceEmbedded Source = "embedded"
	SourceCached   Source = "cached"
	SourcePulled   Source = "pulled"
	SourceFile     Source = "file"
)

var (
	//go:embed snapshot.v1.json
	embeddedSnapshot []byte

	embeddedOnce sync.Once
	embeddedPack *Pack
	embeddedErr  error

	tsPattern             = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)
	providerPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	snapshotSuffixPattern = regexp.MustCompile(`(?:-\d{4}-\d{2}-\d{2}|-\d{8}|-latest)$`)

	validTiers = map[string]struct{}{
		"flagship":  {},
		"mid":       {},
		"mini":      {},
		"nano":      {},
		"reasoning": {},
	}
)

// ModelSpec describes pricing, caching/batching capabilities, and model
// replacement hints for a single model ID.
type ModelSpec struct {
	Provider              string
	Tier                  string
	InputPer1M            float64
	OutputPer1M           float64
	CachedInputPer1M      *float64
	CacheWritePer1M       *float64
	SupportsPromptCaching bool
	SupportsBatch         bool
	BatchDiscountPct      *float64
	LosslessReplacement   string
	DowngradeCandidates   []string
}

// Pack is a validated model intelligence pack (v1).
type Pack struct {
	SchemaVersion string
	PackVersion   string
	GeneratedAt   time.Time
	Currency      string
	Models        map[string]ModelSpec
}

// Info summarizes the intelligence pack version and origin for reports.
type Info struct {
	PackVersion string `json:"pack_version"`
	GeneratedAt string `json:"generated_at"`
	Source      Source `json:"source"`
}

// Info builds a report-friendly summary for this pack.
func (p *Pack) Info(source Source) Info {
	return Info{
		PackVersion: p.PackVersion,
		GeneratedAt: p.GeneratedAt.UTC().Format(time.RFC3339),
		Source:      source,
	}
}

// LookupCanonical resolves model to a canonical pack model ID and ModelSpec
// without mutating caller event records. Resolution priority:
//  1. Exact match on model.
//  2. Lowercased, trimmed exact match.
//  3. Lowercased, trimmed match after stripping a trailing snapshot suffix
//     (-YYYY-MM-DD, -YYYYMMDD, or -latest).
//  4. If a gateway prefix is present (contains '/'), repeat exact and
//     suffix-stripped lookup on the segment after the last '/'.
func (p *Pack) LookupCanonical(model string) (canonicalID string, spec ModelSpec, ok bool) {
	if p == nil {
		return "", ModelSpec{}, false
	}
	if spec, ok := p.Models[model]; ok {
		return model, spec, true
	}

	norm := strings.ToLower(strings.TrimSpace(model))
	if norm == "" {
		return "", ModelSpec{}, false
	}
	if spec, ok := p.Models[norm]; ok {
		return norm, spec, true
	}
	if stripped := snapshotSuffixPattern.ReplaceAllString(norm, ""); stripped != norm && stripped != "" {
		if spec, ok := p.Models[stripped]; ok {
			return stripped, spec, true
		}
	}

	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 && idx+1 < len(norm) {
		base := norm[idx+1:]
		if spec, ok := p.Models[base]; ok {
			return base, spec, true
		}
		if stripped := snapshotSuffixPattern.ReplaceAllString(base, ""); stripped != base && stripped != "" {
			if spec, ok := p.Models[stripped]; ok {
				return stripped, spec, true
			}
		}
	}

	return "", ModelSpec{}, false
}

// Lookup returns the ModelSpec for model if present (including normalized
// snapshot date suffixes and gateway prefixes).
func (p *Pack) Lookup(model string) (ModelSpec, bool) {
	_, spec, ok := p.LookupCanonical(model)
	return spec, ok
}

// EstimateCost calculates the estimated USD cost for a single call without
// separate cache-write token accounting. If tokensCached exceeds tokensIn, it
// is clamped to tokensIn. When cached pricing is absent, cached tokens are
// billed at InputPer1M.
func (p *Pack) EstimateCost(model string, tokensIn, tokensOut, tokensCached int64) (cost float64, priced bool) {
	return p.EstimateCostDetailed(model, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostDetailed calculates the estimated USD cost for a single call,
// accounting for both prompt cache reads (tokensCached) and prompt cache writes
// (tokensCacheWrite) within the total tokensIn budget. When cache pricing is
// absent on a model spec, those tokens fall back to InputPer1M.
func (p *Pack) EstimateCostDetailed(model string, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) (cost float64, priced bool) {
	spec, ok := p.Lookup(model)
	if !ok {
		return 0, false
	}
	return EstimateCostForSpecDetailed(spec, tokensIn, tokensOut, tokensCached, tokensCacheWrite), true
}

// EstimateCostForSpec calculates the estimated USD cost using spec without
// separate cache-write token accounting.
func EstimateCostForSpec(spec ModelSpec, tokensIn, tokensOut, tokensCached int64) float64 {
	return EstimateCostForSpecDetailed(spec, tokensIn, tokensOut, tokensCached, 0)
}

// EstimateCostForSpecDetailed calculates the estimated USD cost using spec,
// clamping tokensCached and tokensCacheWrite so that
// uncachedIn = max(0, tokensIn - tokensCached - tokensCacheWrite).
func EstimateCostForSpecDetailed(spec ModelSpec, tokensIn, tokensOut, tokensCached, tokensCacheWrite int64) float64 {
	if tokensIn < 0 {
		tokensIn = 0
	}
	if tokensOut < 0 {
		tokensOut = 0
	}
	if tokensCached < 0 {
		tokensCached = 0
	}
	if tokensCached > tokensIn {
		tokensCached = tokensIn
	}
	remaining := tokensIn - tokensCached
	if tokensCacheWrite < 0 {
		tokensCacheWrite = 0
	}
	if tokensCacheWrite > remaining {
		tokensCacheWrite = remaining
	}
	uncachedIn := remaining - tokensCacheWrite

	cachedRate := spec.InputPer1M
	if spec.CachedInputPer1M != nil {
		cachedRate = *spec.CachedInputPer1M
	}
	cacheWriteRate := spec.InputPer1M
	if spec.CacheWritePer1M != nil {
		cacheWriteRate = *spec.CacheWritePer1M
	}

	return (float64(uncachedIn)*spec.InputPer1M +
		float64(tokensCached)*cachedRate +
		float64(tokensCacheWrite)*cacheWriteRate +
		float64(tokensOut)*spec.OutputPer1M) / 1_000_000.0
}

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

type cacheMeta struct {
	ETag      string    `json:"etag,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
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

// Load resolves the model intelligence pack following the fail-open priority:
//  1. Explicit FilePath (--intel): strict local load, zero network.
//  2. Fresh valid cache (age < TTL and !Refresh): return cached, zero network.
//  3. Offline (--offline): return stale valid cache if present, else embedded.
//  4. Single pull-only HTTP GET with ETag support; fallback to stale cache or embedded on error.
func Load(opts Options) (*Result, error) {
	// 1. Explicit local file override: strict error on unreadable or invalid JSON.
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

	// 2. Fresh cache hit.
	if !opts.Refresh && hasCached && !meta.UpdatedAt.IsZero() {
		age := now.Sub(meta.UpdatedAt)
		if age >= 0 && age < ttl {
			return &Result{Pack: cachedPack, Source: SourceCached}, nil
		}
	}

	// 3. Offline mode: never touch the network.
	if opts.Offline {
		if hasCached {
			return &Result{Pack: cachedPack, Source: SourceCached}, nil
		}
		return &Result{Pack: Embedded(), Source: SourceEmbedded}, nil
	}

	// 4. Pull-only HTTP GET.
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

	// Best-effort atomic cache persistence.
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

type loadedPack struct {
	*Pack
	rawJSON []byte
}

func warnFallback(w io.Writer, err error, fallback Source) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "ashline: warning: %v; using %s intel pack\n", err, fallback)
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
	cleanup := func() {
		_ = os.Remove(tmpName)
	}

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

// rawPack mirrors schema/intel.v1.json exactly for strict decoding.
type rawPack struct {
	SchemaVersion json.RawMessage            `json:"schema_version"`
	PackVersion   json.RawMessage            `json:"pack_version"`
	GeneratedAt   json.RawMessage            `json:"generated_at"`
	Currency      json.RawMessage            `json:"currency"`
	Models        map[string]json.RawMessage `json:"models"`
}

type rawModelSpec struct {
	Provider              json.RawMessage `json:"provider"`
	Tier                  json.RawMessage `json:"tier"`
	InputPer1M            json.RawMessage `json:"input_per_1m"`
	OutputPer1M           json.RawMessage `json:"output_per_1m"`
	CachedInputPer1M      json.RawMessage `json:"cached_input_per_1m"`
	CacheWritePer1M       json.RawMessage `json:"cache_write_per_1m"`
	SupportsPromptCaching json.RawMessage `json:"supports_prompt_caching"`
	SupportsBatch         json.RawMessage `json:"supports_batch"`
	BatchDiscountPct      json.RawMessage `json:"batch_discount_pct"`
	LosslessReplacement   json.RawMessage `json:"lossless_replacement"`
	DowngradeCandidates   json.RawMessage `json:"downgrade_candidates"`
}

// Parse strictly validates raw JSON bytes against schema/intel.v1.json.
func Parse(data []byte) (*Pack, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw rawPack
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("trailing data after json object")
	}

	schemaVersion, err := decodeRequiredString("schema_version", raw.SchemaVersion, 1, 16)
	if err != nil {
		return nil, err
	}
	if schemaVersion != SchemaVersionV1 {
		return nil, fmt.Errorf("unsupported schema_version: %q", schemaVersion)
	}

	packVersion, err := decodeRequiredString("pack_version", raw.PackVersion, 1, 64)
	if err != nil {
		return nil, err
	}

	genStr, err := decodeRequiredString("generated_at", raw.GeneratedAt, 1, 64)
	if err != nil {
		return nil, err
	}
	if !tsPattern.MatchString(genStr) {
		return nil, fmt.Errorf("invalid generated_at format: %q", genStr)
	}
	genAt, err := time.Parse(time.RFC3339Nano, genStr)
	if err != nil {
		return nil, fmt.Errorf("invalid generated_at value: %w", err)
	}

	currency, err := decodeRequiredString("currency", raw.Currency, 1, 16)
	if err != nil {
		return nil, err
	}
	if currency != CurrencyUSD {
		return nil, fmt.Errorf("unsupported currency: %q", currency)
	}

	if len(raw.Models) == 0 {
		return nil, errors.New("field \"models\" must be a non-empty object")
	}

	models := make(map[string]ModelSpec, len(raw.Models))
	for modelID, rawSpecBytes := range raw.Models {
		idLen := utf8.RuneCountInString(modelID)
		if idLen < 1 || idLen > 128 {
			return nil, fmt.Errorf("model ID %q length %d outside [1,128]", modelID, idLen)
		}
		spec, err := parseModelSpec(modelID, rawSpecBytes)
		if err != nil {
			return nil, err
		}
		models[modelID] = spec
	}

	// Ensure all referenced replacement/downgrade targets exist in this pack.
	for modelID, spec := range models {
		if spec.LosslessReplacement != "" {
			if _, ok := models[spec.LosslessReplacement]; !ok {
				return nil, fmt.Errorf("model %q references unknown lossless_replacement %q", modelID, spec.LosslessReplacement)
			}
		}
		for _, cand := range spec.DowngradeCandidates {
			if _, ok := models[cand]; !ok {
				return nil, fmt.Errorf("model %q references unknown downgrade_candidate %q", modelID, cand)
			}
		}
	}

	return &Pack{
		SchemaVersion: schemaVersion,
		PackVersion:   packVersion,
		GeneratedAt:   genAt.UTC(),
		Currency:      currency,
		Models:        models,
	}, nil
}

func parseModelSpec(modelID string, data []byte) (ModelSpec, error) {
	var spec ModelSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw rawModelSpec
	if err := dec.Decode(&raw); err != nil {
		return spec, fmt.Errorf("model %q invalid spec: %w", modelID, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return spec, fmt.Errorf("model %q has trailing data", modelID)
	}

	prefix := fmt.Sprintf("models.%s.", modelID)
	var err error

	spec.Provider, err = decodeRequiredString(prefix+"provider", raw.Provider, 1, 64)
	if err != nil {
		return spec, err
	}
	if !providerPattern.MatchString(spec.Provider) {
		return spec, fmt.Errorf("invalid %sprovider format: %q", prefix, spec.Provider)
	}

	spec.Tier, err = decodeRequiredString(prefix+"tier", raw.Tier, 1, 32)
	if err != nil {
		return spec, err
	}
	if _, ok := validTiers[spec.Tier]; !ok {
		return spec, fmt.Errorf("invalid %stier: %q", prefix, spec.Tier)
	}

	spec.InputPer1M, err = decodeRequiredFloat(prefix+"input_per_1m", raw.InputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.OutputPer1M, err = decodeRequiredFloat(prefix+"output_per_1m", raw.OutputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}

	spec.CachedInputPer1M, err = decodeOptionalFloat(prefix+"cached_input_per_1m", raw.CachedInputPer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}
	spec.CacheWritePer1M, err = decodeOptionalFloat(prefix+"cache_write_per_1m", raw.CacheWritePer1M, 0, math.Inf(1))
	if err != nil {
		return spec, err
	}

	supportsCaching, err := decodeOptionalBool(prefix+"supports_prompt_caching", raw.SupportsPromptCaching)
	if err != nil {
		return spec, err
	}
	if supportsCaching != nil {
		spec.SupportsPromptCaching = *supportsCaching
	}

	supportsBatch, err := decodeOptionalBool(prefix+"supports_batch", raw.SupportsBatch)
	if err != nil {
		return spec, err
	}
	if supportsBatch != nil {
		spec.SupportsBatch = *supportsBatch
	}

	spec.BatchDiscountPct, err = decodeOptionalFloat(prefix+"batch_discount_pct", raw.BatchDiscountPct, 0, 100)
	if err != nil {
		return spec, err
	}

	lossless, err := decodeOptionalString(prefix+"lossless_replacement", raw.LosslessReplacement, 1, 128)
	if err != nil {
		return spec, err
	}
	if lossless != nil {
		spec.LosslessReplacement = *lossless
	}

	spec.DowngradeCandidates, err = decodeOptionalStringSlice(prefix+"downgrade_candidates", raw.DowngradeCandidates, 1, 128)
	if err != nil {
		return spec, err
	}

	return spec, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeRequiredString(name string, raw json.RawMessage, minLen, maxLen int) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return "", fmt.Errorf("field %q must be a string, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("field %q must be a string", name)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("invalid string field %q: %w", name, err)
	}
	n := utf8.RuneCountInString(s)
	if n < minLen || n > maxLen {
		return "", fmt.Errorf("field %q length %d outside [%d,%d]", name, n, minLen, maxLen)
	}
	return s, nil
}

func decodeOptionalString(name string, raw json.RawMessage, minLen, maxLen int) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	s, err := decodeRequiredString(name, raw, minLen, maxLen)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func decodeRequiredFloat(name string, raw json.RawMessage, minVal, maxVal float64) (float64, error) {
	if len(raw) == 0 {
		return 0, fmt.Errorf("missing required field %q", name)
	}
	if isJSONNull(raw) {
		return 0, fmt.Errorf("field %q must be a number, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' {
		return 0, fmt.Errorf("field %q must be a number", name)
	}
	var v float64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return 0, fmt.Errorf("invalid number field %q: %w", name, err)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("field %q must be finite", name)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("field %q value %v outside [%v,%v]", name, v, minVal, maxVal)
	}
	return v, nil
}

func decodeOptionalFloat(name string, raw json.RawMessage, minVal, maxVal float64) (*float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := decodeRequiredFloat(name, raw, minVal, maxVal)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func decodeOptionalBool(name string, raw json.RawMessage) (*bool, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be a boolean, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
		return nil, fmt.Errorf("field %q must be a boolean", name)
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return nil, fmt.Errorf("invalid boolean field %q: %w", name, err)
	}
	return &b, nil
}

func decodeOptionalStringSlice(name string, raw json.RawMessage, minLen, maxLen int) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("field %q must be an array, got null", name)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("field %q must be an array", name)
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid array field %q: %w", name, err)
	}
	items := make([]string, 0, len(rawItems))
	seen := make(map[string]struct{}, len(rawItems))
	for i, ri := range rawItems {
		s, err := decodeRequiredString(fmt.Sprintf("%s[%d]", name, i), ri, minLen, maxLen)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[s]; dup {
			return nil, fmt.Errorf("field %q contains duplicate entry %q", name, s)
		}
		seen[s] = struct{}{}
		items = append(items, s)
	}
	return items, nil
}
