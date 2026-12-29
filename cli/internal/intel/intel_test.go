package intel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-12
}

func makePackJSON(t *testing.T, packVersion string, gpt41Input float64) []byte {
	t.Helper()
	payload := map[string]any{
		"schema_version": "1",
		"pack_version":   packVersion,
		"generated_at":   "2026-12-23T18:00:00Z",
		"currency":       "USD",
		"models": map[string]any{
			"gpt-4.1": map[string]any{
				"provider":                "openai",
				"tier":                    "flagship",
				"input_per_1m":            gpt41Input,
				"output_per_1m":           8.0,
				"cached_input_per_1m":     0.5,
				"supports_prompt_caching": true,
				"supports_batch":          true,
				"batch_discount_pct":      50,
				"downgrade_candidates":    []string{"gpt-4.1-mini"},
			},
			"gpt-4.1-mini": map[string]any{
				"provider":                "openai",
				"tier":                    "mini",
				"input_per_1m":            0.4,
				"output_per_1m":           1.6,
				"cached_input_per_1m":     0.1,
				"supports_prompt_caching": true,
				"supports_batch":          true,
				"batch_discount_pct":      50,
			},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal pack: %v", err)
	}
	return b
}

func TestEmbeddedSnapshotIsValid(t *testing.T) {
	pack := Embedded()
	for _, m := range []string{
		"gpt-4o",
		"gpt-4o-mini",
		"gpt-4.1",
		"gpt-4.1-mini",
		"gpt-4.1-nano",
		"gpt-5",
		"gpt-5-mini",
		"gpt-5-nano",
		"o3",
		"o3-mini",
		"o4-mini",
		"claude-sonnet-4-5",
		"claude-sonnet-4-20250514",
		"claude-3-7-sonnet-20250219",
		"claude-3-5-sonnet-20241022",
		"claude-haiku-4-5",
		"claude-3-5-haiku-20241022",
		"claude-opus-4-1-20250805",
	} {
		if _, ok := pack.Lookup(m); !ok {
			t.Errorf("embedded snapshot missing expected model %q", m)
		}
	}
}

func TestEstimateCostAndCachingClamp(t *testing.T) {
	pack := Embedded()
	// gpt-4.1-mini: in $0.40, cached $0.10, out $1.60
	cost, priced := pack.EstimateCost("gpt-4.1-mini", 1_000_000, 250_000, 400_000)
	if !priced || !almostEqual(cost, 0.68) {
		t.Fatalf("expected (0.68, true), got (%.12f, %v)", cost, priced)
	}
	// Clamping cached > tokens_in
	cost, priced = pack.EstimateCost("gpt-4o", 1_000_000, 100_000, 2_000_000)
	if !priced || !almostEqual(cost, 1.25+1.00) {
		t.Fatalf("expected clamped (2.25, true), got (%.12f, %v)", cost, priced)
	}
	// Unknown model
	if c, ok := pack.EstimateCost("does-not-exist", 1000, 1000, 0); ok || c != 0 {
		t.Fatalf("expected (0, false), got (%f, %v)", c, ok)
	}
}

func TestEstimateCostDetailed_CacheWriteAndClamping(t *testing.T) {
	pack := Embedded()
	// claude-sonnet-4-5: in $3.00, cached $0.30, cache_write $3.75, out $15.00
	// tokens_in = 1,000,000 (200k uncached + 500k cache_read + 300k cache_write)
	// tokens_out = 100,000
	cost, priced := pack.EstimateCostDetailed("claude-sonnet-4-5", 1_000_000, 100_000, 500_000, 300_000)
	want := 0.2*3.00 + 0.5*0.30 + 0.3*3.75 + 0.1*15.00
	if !priced || !almostEqual(cost, want) {
		t.Fatalf("expected (%.12f, true), got (%.12f, %v)", want, cost, priced)
	}

	// Clamp cache_write to remaining budget (tokens_in - tokens_cached).
	// tokens_in=1,000,000, cached=700,000, cache_write=800,000 -> effective cache_write=300,000, uncached=0.
	cost, priced = pack.EstimateCostDetailed("claude-sonnet-4-5", 1_000_000, 0, 700_000, 800_000)
	want = 0.7*0.30 + 0.3*3.75
	if !priced || !almostEqual(cost, want) {
		t.Fatalf("expected clamped (%.12f, true), got (%.12f, %v)", want, cost, priced)
	}

	// Negative cache_write clamped to 0.
	cost, priced = pack.EstimateCostDetailed("claude-sonnet-4-5", 1_000_000, 0, 200_000, -50_000)
	want = 0.8*3.00 + 0.2*0.30
	if !priced || !almostEqual(cost, want) {
		t.Fatalf("expected negative-clamped (%.12f, true), got (%.12f, %v)", want, cost, priced)
	}

	// When model has no cache_write_per_1m (gpt-4.1: in $2.00, cached $0.50), cache_write falls back to InputPer1M.
	cost, priced = pack.EstimateCostDetailed("gpt-4.1", 1_000_000, 0, 400_000, 200_000)
	want = 0.4*2.00 + 0.4*0.50 + 0.2*2.00
	if !priced || !almostEqual(cost, want) {
		t.Fatalf("expected fallback rate (%.12f, true), got (%.12f, %v)", want, cost, priced)
	}
}

func TestEstimateCostForSpec_LongContextTierBoundaryAndFallbackRates(t *testing.T) {
	threshold := int64(100)
	longInput, longOutput := 3.0, 5.0
	baseCached, baseWrite := 0.5, 1.5
	spec := ModelSpec{
		InputPer1M: 1, OutputPer1M: 2,
		CachedInputPer1M: &baseCached, CacheWritePer1M: &baseWrite,
		LongContextThresholdTokens: &threshold,
		LongContextInputPer1M:      &longInput, LongContextOutputPer1M: &longOutput,
	}
	// Exactly at the threshold retains the standard input/output and cache rates.
	got := EstimateCostForSpecDetailed(spec, 100, 10, 20, 10)
	want := (70*1.0 + 20*0.5 + 10*1.5 + 10*2.0) / 1_000_000
	if !almostEqual(got, want) {
		t.Fatalf("cost at threshold = %.12f, want %.12f", got, want)
	}
	// One token above the threshold selects long input/output prices. Missing
	// long cached/cache-write prices both fall back to long-context input price.
	got = EstimateCostForSpecDetailed(spec, 101, 10, 20, 10)
	want = (71*3.0 + 20*3.0 + 10*3.0 + 10*5.0) / 1_000_000
	if !almostEqual(got, want) {
		t.Fatalf("cost above threshold = %.12f, want %.12f", got, want)
	}
	base := EstimateCostForSpecBaseDetailed(spec, 101, 10, 20, 10)
	baseWant := (71*1.0 + 20*0.5 + 10*1.5 + 10*2.0) / 1_000_000
	if !almostEqual(base, baseWant) {
		t.Fatalf("hypothetical base cost = %.12f, want %.12f", base, baseWant)
	}

	longCached, longWrite := 0.25, 4.0
	spec.LongContextCachedInputPer1M = &longCached
	spec.LongContextCacheWritePer1M = &longWrite
	got = EstimateCostForSpecDetailed(spec, 101, 10, 20, 10)
	want = (71*3.0 + 20*0.25 + 10*4.0 + 10*5.0) / 1_000_000
	if !almostEqual(got, want) {
		t.Fatalf("cost with explicit long-context cache rates = %.12f, want %.12f", got, want)
	}
}

func TestLoad_Pull200WritesCacheAndFreshCacheSkipsNetwork(t *testing.T) {
	var hits atomic.Int32
	body := makePackJSON(t, "2026-12-23-remote", 1.75)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.ContentLength > 0 {
			t.Errorf("expected empty body, got ContentLength=%d", r.ContentLength)
		}
		if got := r.Header.Get("User-Agent"); got != UserAgent {
			t.Errorf("expected User-Agent %q, got %q", UserAgent, got)
		}
		// Only generic headers allowed (no auth/user/telemetry headers).
		for k := range r.Header {
			lk := strings.ToLower(k)
			if lk != "user-agent" && lk != "accept-encoding" && lk != "if-none-match" {
				t.Errorf("unexpected outgoing header %q: %v", k, r.Header[k])
			}
		}
		w.Header().Set("ETag", `"etag-v1"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	baseTime := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)

	res, err := Load(Options{
		URL:      srv.URL,
		CacheDir: cacheDir,
		Now:      func() time.Time { return baseTime },
	})
	if err != nil {
		t.Fatalf("Load pull error: %v", err)
	}
	if res.Source != SourcePulled || res.Pack.PackVersion != "2026-12-23-remote" {
		t.Fatalf("unexpected pull result: source=%s version=%s", res.Source, res.Pack.PackVersion)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}

	// Verify cache + meta persisted.
	if _, err := os.Stat(filepath.Join(cacheDir, cacheFileName)); err != nil {
		t.Fatalf("expected cached pack file: %v", err)
	}
	metaBytes, err := os.ReadFile(filepath.Join(cacheDir, metaFileName))
	if err != nil {
		t.Fatalf("expected cache meta file: %v", err)
	}
	var meta cacheMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("invalid meta json: %v", err)
	}
	if meta.ETag != `"etag-v1"` {
		t.Fatalf("expected etag-v1, got %q", meta.ETag)
	}

	// Second call within 24h TTL uses cache with zero HTTP hits.
	res2, err := Load(Options{
		URL:      srv.URL,
		CacheDir: cacheDir,
		Now:      func() time.Time { return baseTime.Add(23 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("Load cached error: %v", err)
	}
	if res2.Source != SourceCached || res2.Pack.PackVersion != "2026-12-23-remote" {
		t.Fatalf("unexpected cached result: source=%s version=%s", res2.Source, res2.Pack.PackVersion)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected fresh cache to skip network, got %d hits", hits.Load())
	}
}

func TestLoad_304NotModifiedRefreshesTimestamp(t *testing.T) {
	var seenETag atomic.Value
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seenETag.Store(r.Header.Get("If-None-Match"))
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	oldTime := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	newTime := oldTime.Add(48 * time.Hour)
	if err := writeCacheAtomic(cacheDir, makePackJSON(t, "cached-v1", 2.0), cacheMeta{
		ETag:      `"etag-old"`,
		UpdatedAt: oldTime,
	}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	res, err := Load(Options{
		URL:      srv.URL,
		CacheDir: cacheDir,
		Now:      func() time.Time { return newTime },
	})
	if err != nil {
		t.Fatalf("Load 304 error: %v", err)
	}
	if res.Source != SourceCached || res.Pack.PackVersion != "cached-v1" {
		t.Fatalf("unexpected 304 result: %s / %s", res.Source, res.Pack.PackVersion)
	}
	if got := seenETag.Load().(string); got != `"etag-old"` {
		t.Fatalf("expected If-None-Match %q, got %q", `"etag-old"`, got)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 hit, got %d", hits.Load())
	}

	// Timestamp should now be refreshed, so next call skips network.
	res2, err := Load(Options{
		URL:      srv.URL,
		CacheDir: cacheDir,
		Now:      func() time.Time { return newTime.Add(1 * time.Hour) },
	})
	if err != nil {
		t.Fatalf("Load after 304 error: %v", err)
	}
	if res2.Source != SourceCached || hits.Load() != 1 {
		t.Fatalf("expected refreshed cache hit with 1 total HTTP hit, got source=%s hits=%d", res2.Source, hits.Load())
	}
}

func TestLoad_BadJSONFallsBackToEmbedded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"schema_version":"1","bad":true}`))
	}))
	defer srv.Close()

	var stderr bytes.Buffer
	res, err := Load(Options{
		URL:      srv.URL,
		CacheDir: t.TempDir(),
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("expected fail-open fallback, got error: %v", err)
	}
	if res.Source != SourceEmbedded {
		t.Fatalf("expected embedded fallback, got %s", res.Source)
	}
	if lines := strings.Split(strings.TrimSpace(stderr.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "warning:") {
		t.Fatalf("expected 1 concise warning line on stderr, got %q", stderr.String())
	}
}

func TestLoad_TimeoutAnd500FallBackToStaleCacheOrEmbedded(t *testing.T) {
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv500.Close()

	cacheDir := t.TempDir()
	staleTime := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := writeCacheAtomic(cacheDir, makePackJSON(t, "stale-v1", 2.0), cacheMeta{UpdatedAt: staleTime}); err != nil {
		t.Fatalf("seed stale cache: %v", err)
	}

	var stderr bytes.Buffer
	res, err := Load(Options{
		URL:      srv500.URL,
		CacheDir: cacheDir,
		Now:      func() time.Time { return staleTime.Add(72 * time.Hour) },
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("500 fallback err: %v", err)
	}
	if res.Source != SourceCached || res.Pack.PackVersion != "stale-v1" {
		t.Fatalf("expected stale cache fallback, got %s / %s", res.Source, res.Pack.PackVersion)
	}
	if !strings.Contains(stderr.String(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 warning, got %q", stderr.String())
	}

	// Timeout with empty cache -> embedded.
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer srvSlow.Close()

	stderr.Reset()
	resSlow, err := Load(Options{
		URL:      srvSlow.URL,
		CacheDir: t.TempDir(),
		Timeout:  50 * time.Millisecond,
		Stderr:   &stderr,
	})
	if err != nil {
		t.Fatalf("timeout fallback err: %v", err)
	}
	if resSlow.Source != SourceEmbedded {
		t.Fatalf("expected embedded fallback on timeout, got %s", resSlow.Source)
	}
	if stderr.Len() == 0 {
		t.Fatalf("expected warning on timeout fallback")
	}
}

func TestLoad_OfflineMakesZeroRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Empty cache -> embedded.
	res, err := Load(Options{
		URL:      srv.URL,
		CacheDir: t.TempDir(),
		Offline:  true,
	})
	if err != nil || res.Source != SourceEmbedded {
		t.Fatalf("expected embedded offline, got (%v, %v)", res, err)
	}

	// Stale cache -> cached.
	cacheDir := t.TempDir()
	stale := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := writeCacheAtomic(cacheDir, makePackJSON(t, "offline-stale", 2.0), cacheMeta{UpdatedAt: stale}); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	res2, err := Load(Options{
		URL:      srv.URL,
		CacheDir: cacheDir,
		Offline:  true,
		Refresh:  true,
		Now:      func() time.Time { return stale.Add(96 * time.Hour) },
	})
	if err != nil || res2.Source != SourceCached || res2.Pack.PackVersion != "offline-stale" {
		t.Fatalf("expected offline stale cache, got (%v, %v)", res2, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP hits in offline mode, got %d", hits.Load())
	}
}

func TestLoad_FileOverrideStrict(t *testing.T) {
	dir := t.TempDir()
	goodFile := filepath.Join(dir, "custom.json")
	if err := os.WriteFile(goodFile, makePackJSON(t, "local-custom", 1.25), 0o600); err != nil {
		t.Fatalf("write good file: %v", err)
	}

	res, err := Load(Options{FilePath: goodFile})
	if err != nil {
		t.Fatalf("Load --intel error: %v", err)
	}
	if res.Source != SourceFile || res.Pack.PackVersion != "local-custom" {
		t.Fatalf("unexpected file result: %s / %s", res.Source, res.Pack.PackVersion)
	}

	if _, err := Load(Options{FilePath: filepath.Join(dir, "missing.json")}); err == nil {
		t.Fatalf("expected error for missing --intel file")
	}

	badFile := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badFile, []byte(`{"not":"valid"}`), 0o600); err != nil {
		t.Fatalf("write bad file: %v", err)
	}
	if _, err := Load(Options{FilePath: badFile}); err == nil {
		t.Fatalf("expected error for invalid --intel file")
	}
}

func TestLookupCanonical_Normalization(t *testing.T) {
	pack := &Pack{
		Models: map[string]ModelSpec{
			"gpt-4o":                     {Provider: "openai", Tier: "flagship", InputPer1M: 2.5, OutputPer1M: 10.0},
			"gpt-4.1-mini":               {Provider: "openai", Tier: "mini", InputPer1M: 0.4, OutputPer1M: 1.6},
			"gpt-5":                      {Provider: "openai", Tier: "flagship", InputPer1M: 1.25, OutputPer1M: 10.0},
			"claude-sonnet-4-5":          {Provider: "anthropic", Tier: "mid", InputPer1M: 3.0, OutputPer1M: 15.0},
			"claude-haiku-4-5":           {Provider: "anthropic", Tier: "mini", InputPer1M: 1.0, OutputPer1M: 5.0},
			"claude-3-5-sonnet-20241022": {Provider: "anthropic", Tier: "mid", InputPer1M: 3.0, OutputPer1M: 15.0},
		},
	}
	cases := []struct {
		input     string
		wantID    string
		wantFound bool
	}{
		{"gpt-4o-2024-08-06", "gpt-4o", true},
		{"gpt-4.1-mini-2025-04-14", "gpt-4.1-mini", true},
		{"gpt-5-2025-08-07", "gpt-5", true},
		{"claude-sonnet-4-5-20250929", "claude-sonnet-4-5", true},
		{"claude-haiku-4-5-20251001", "claude-haiku-4-5", true},
		{"openai/gpt-4o", "gpt-4o", true},
		{"anthropic/claude-sonnet-4-5", "claude-sonnet-4-5", true},
		{"openrouter/openai/gpt-4o-2024-08-06", "gpt-4o", true},
		{"gpt-4o-latest", "gpt-4o", true},
		{"  OpenAI/GPT-4O-2024-08-06  ", "gpt-4o", true},
		{"claude-3-5-sonnet-20241022", "claude-3-5-sonnet-20241022", true},
		{"my-custom-finetune-2025-01-01", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			gotID, _, gotOK := pack.LookupCanonical(tc.input)
			if gotOK != tc.wantFound || gotID != tc.wantID {
				t.Fatalf("LookupCanonical(%q) = (%q, %v), want (%q, %v)", tc.input, gotID, gotOK, tc.wantID, tc.wantFound)
			}
			_, lookupOK := pack.Lookup(tc.input)
			if lookupOK != tc.wantFound {
				t.Fatalf("Lookup(%q) ok = %v, want %v", tc.input, lookupOK, tc.wantFound)
			}
		})
	}

	// Ensure EstimateCostDetailed also uses normalized lookup.
	if cost, ok := pack.EstimateCostDetailed("openrouter/openai/gpt-4o-2024-08-06", 1_000_000, 100_000, 0, 0); !ok || !almostEqual(cost, 3.50) {
		t.Fatalf("expected (3.50, true) for prefixed dated gpt-4o, got (%f, %v)", cost, ok)
	}
}

func TestLookupByProvider_PreciseMatchAndFallback(t *testing.T) {
	pack := &Pack{Models: map[string]ModelSpec{
		"deepseek-r1":          {Provider: "deepseek", InputPer1M: 2, OutputPer1M: 8, CanonicalModel: "deepseek-r1"},
		"together/deepseek-r1": {Provider: "together", InputPer1M: 3, OutputPer1M: 12, CanonicalModel: "deepseek-r1"},
		"openrouter/gpt-4o":    {Provider: "openrouter", InputPer1M: 1, OutputPer1M: 4, CanonicalModel: "gpt-4o"},
		"gpt-4o":               {Provider: "openai", InputPer1M: 2.5, OutputPer1M: 10, CanonicalModel: "gpt-4o"},
	}}
	tests := []struct {
		name, provider, model, wantID string
		wantInput                     float64
	}{
		{"provider-prefixed ID", "together", "deepseek-r1", "together/deepseek-r1", 3},
		{"provider normalized", " TOGETHER ", " DeepSeek-R1-2025-05-28 ", "together/deepseek-r1", 3},
		{"gateway prefix fallback", "openrouter", "openrouter/deepseek-r1-2025-05-28", "deepseek-r1", 2},
		{"single provider match", "openai", "gpt-4o-latest", "gpt-4o", 2.5},
		{"canonical fallback", "unknown", "gpt-4o", "gpt-4o", 2.5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, spec, ok := pack.LookupByProvider(tc.provider, tc.model)
			if !ok {
				t.Fatal("expected lookup to succeed")
			}
			if id != tc.wantID || spec.InputPer1M != tc.wantInput {
				t.Fatalf("lookup = (%q, input=%v), want (%q, input=%v)", id, spec.InputPer1M, tc.wantID, tc.wantInput)
			}
		})
	}
}

func TestCandidatesByCanonical_IsDeterministic(t *testing.T) {
	pack := &Pack{Models: map[string]ModelSpec{
		"z-provider/model": {Provider: "z-provider", CanonicalModel: "base-model"},
		"model":            {Provider: "first", CanonicalModel: "base-model"},
		"alias":            {Provider: "first", CanonicalModel: "base-model"},
		"other":            {Provider: "other", CanonicalModel: "different"},
	}}
	candidates := pack.CandidatesByCanonical(" BASE-MODEL ")
	wantIDs := []string{"alias", "model", "z-provider/model"}
	if len(candidates) != len(wantIDs) {
		t.Fatalf("got %d candidates, want %d", len(candidates), len(wantIDs))
	}
	for i, want := range wantIDs {
		if candidates[i].ID != want {
			t.Errorf("candidate %d ID = %q, want %q", i, candidates[i].ID, want)
		}
	}
	gotIDs := make([]string, len(candidates))
	for i := range candidates {
		gotIDs[i] = candidates[i].ID
	}
	if !sort.StringsAreSorted(gotIDs) {
		t.Fatalf("candidate IDs are not sorted: %v", gotIDs)
	}
}

func TestParse_ValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"unknown top field", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","extra":1,"models":{"m":{"provider":"openai","tier":"mini","input_per_1m":1,"output_per_1m":2}}}`},
		{"unknown model field", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"mini","input_per_1m":1,"output_per_1m":2,"extra":true}}}`},
		{"invalid tier", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"giant","input_per_1m":1,"output_per_1m":2}}}`},
		{"negative price", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"mini","input_per_1m":-1,"output_per_1m":2}}}`},
		{"unknown replacement ref", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"flagship","input_per_1m":1,"output_per_1m":2,"lossless_replacement":"missing"}}}`},
		{"duplicate downgrade candidate", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"flagship","input_per_1m":2,"output_per_1m":4,"downgrade_candidates":["s","s"]},"s":{"provider":"openai","tier":"mini","input_per_1m":0.2,"output_per_1m":0.4}}}`},
		{"batch discount over 100", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"mini","input_per_1m":1,"output_per_1m":2,"supports_batch":true,"batch_discount_pct":120}}}`},
		{"wrong currency", `{"schema_version":"1","pack_version":"1","generated_at":"2026-12-23T00:00:00Z","currency":"EUR","models":{"m":{"provider":"openai","tier":"mini","input_per_1m":1,"output_per_1m":2}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.body)); err == nil {
				t.Fatalf("expected Parse error for %s", tc.name)
			}
		})
	}
}

func TestParse_NewIntelFieldsAndValidation(t *testing.T) {
	body := `{"schema_version":"1","pack_version":"new-fields","generated_at":"2026-12-26T00:00:00Z","currency":"USD","models":{"m":{"provider":"openai","tier":"reasoning","input_per_1m":1,"output_per_1m":2,"canonical_model":"base-m","region_scope":"regional","supports_reasoning":true,"reasoning_effort_levels":["low","high"],"min_cache_tokens":1024,"max_context_tokens":200000,"supports_tool_calling":true,"supports_structured_outputs":false,"supported_apis":["chat.completions","responses"],"status":"active","deprecated_date":"2027-01-01","best_for_tags":["coding","reasoning"]}}}`
	pack, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse new fields: %v", err)
	}
	spec := pack.Models["m"]
	if spec.CanonicalModel != "base-m" || spec.RegionScope != "regional" || !spec.SupportsReasoning || *spec.MinCacheTokens != 1024 || *spec.MaxContextTokens != 200000 {
		t.Fatalf("new scalar fields not parsed: %+v", spec)
	}
	if len(spec.ReasoningEffortLevels) != 2 || len(spec.SupportedAPIs) != 2 || len(spec.BestForTags) != 2 || spec.DeprecatedDate != "2027-01-01" {
		t.Fatalf("new array/date fields not parsed: %+v", spec)
	}

	invalid := []string{
		`"min_cache_tokens":-1`,
		`"min_cache_tokens":1.5`,
		`"max_context_tokens":0`,
		`"region_scope":"planetary"`,
		`"supported_apis":["unknown"]`,
		`"best_for_tags":["coding","reasoning","general","classification"]`,
		`"deprecated_date":"tomorrow"`,
	}
	for _, field := range invalid {
		t.Run(field, func(t *testing.T) {
			mutated := body
			if strings.HasPrefix(field, `"best_for_tags"`) {
				mutated = strings.Replace(mutated, `"best_for_tags":["coding","reasoning"]`, field, 1)
			} else if strings.HasPrefix(field, `"deprecated_date"`) {
				mutated = strings.Replace(mutated, `"deprecated_date":"2027-01-01"`, field, 1)
			} else if strings.HasPrefix(field, `"max_context_tokens"`) {
				mutated = strings.Replace(mutated, `"max_context_tokens":200000`, field, 1)
			} else if strings.HasPrefix(field, `"supported_apis"`) {
				mutated = strings.Replace(mutated, `"supported_apis":["chat.completions","responses"]`, field, 1)
			} else {
				mutated = strings.Replace(mutated, `"min_cache_tokens":1024`, field, 1)
			}
			if _, err := Parse([]byte(mutated)); err == nil {
				t.Fatalf("expected invalid field to fail parsing: %s", field)
			}
		})
	}
}

func TestParseV040LifecycleFamilyAndLongContextFields(t *testing.T) {
	raw := `{
		"schema_version": "1",
		"pack_version": "2026-12-29",
		"generated_at": "2026-12-29T00:00:00Z",
		"currency": "USD",
		"models": {
			"gemini-pro": {
				"provider": "google",
				"tier": "flagship",
				"input_per_1m": 1.25,
				"output_per_1m": 10,
				"release_date": "2026-06-15",
				"model_family": "google/gemini-pro",
				"long_context_threshold_tokens": 200000,
				"long_context_input_per_1m": 2.5,
				"long_context_output_per_1m": 15,
				"long_context_cached_input_per_1m": 0.625,
				"long_context_cache_write_per_1m": 3.0
			},
			"gpt-next": {
				"provider": "openai",
				"tier": "flagship",
				"input_per_1m": 2.0,
				"output_per_1m": 8.0,
				"release_date": "2026-11-01T12:00:00Z",
				"model_family": "openai/gpt-flagship"
			}
		}
	}`
	pack, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("expected valid v0.4.0 fields to parse, got error: %v", err)
	}
	gp := pack.Models["gemini-pro"]
	if gp.ReleaseDate != "2026-06-15" || gp.ModelFamily != "google/gemini-pro" {
		t.Fatalf("unexpected metadata: release_date=%q model_family=%q", gp.ReleaseDate, gp.ModelFamily)
	}
	if gp.LongContextThresholdTokens == nil || *gp.LongContextThresholdTokens != 200000 {
		t.Fatalf("expected threshold 200000, got %v", gp.LongContextThresholdTokens)
	}
	if gp.LongContextInputPer1M == nil || *gp.LongContextInputPer1M != 2.5 {
		t.Fatalf("expected long_context_input_per_1m=2.5, got %v", gp.LongContextInputPer1M)
	}
	if gp.LongContextOutputPer1M == nil || *gp.LongContextOutputPer1M != 15 {
		t.Fatalf("expected long_context_output_per_1m=15, got %v", gp.LongContextOutputPer1M)
	}
	if gp.LongContextCachedInputPer1M == nil || *gp.LongContextCachedInputPer1M != 0.625 {
		t.Fatalf("expected long_context_cached_input_per_1m=0.625, got %v", gp.LongContextCachedInputPer1M)
	}
	if gp.LongContextCacheWritePer1M == nil || *gp.LongContextCacheWritePer1M != 3.0 {
		t.Fatalf("expected long_context_cache_write_per_1m=3.0, got %v", gp.LongContextCacheWritePer1M)
	}
	if got := pack.Models["gpt-next"].ReleaseDate; got != "2026-11-01T12:00:00Z" {
		t.Fatalf("expected RFC3339 release_date, got %q", got)
	}
}

func TestParseV040RejectsInvalidAndPartialFields(t *testing.T) {
	cases := []struct {
		name  string
		extra string
	}{
		{"invalid_release_date", `,"release_date":"2026/06/15"`},
		{"invalid_model_family_uppercase", `,"model_family":"OpenAI/GPT"`},
		{"invalid_model_family_space", `,"model_family":"openai gpt"`},
		{"threshold_zero", `,"long_context_threshold_tokens":0,"long_context_input_per_1m":2,"long_context_output_per_1m":8`},
		{"threshold_without_prices", `,"long_context_threshold_tokens":200000`},
		{"threshold_missing_output", `,"long_context_threshold_tokens":200000,"long_context_input_per_1m":2`},
		{"price_without_threshold", `,"long_context_input_per_1m":2,"long_context_output_per_1m":8`},
		{"cached_price_without_threshold", `,"long_context_cached_input_per_1m":0.5`},
		{"unknown_field_rejected", `,"future_field":123`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := fmt.Sprintf(`{
				"schema_version": "1",
				"pack_version": "2026-12-29",
				"generated_at": "2026-12-29T00:00:00Z",
				"currency": "USD",
				"models": {
					"m": {"provider":"openai","tier":"mid","input_per_1m":1,"output_per_1m":4%s}
				}
			}`, tc.extra)
			if _, err := Parse([]byte(doc)); err == nil {
				t.Fatalf("expected error for case %s", tc.name)
			}
		})
	}
}
