package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

var providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func loadCurated(path string) (*curatedFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read curated config %q: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c curatedFile
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("decode curated config %q: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("trailing data in curated config %q", path)
	}
	if c.SchemaVersion != intel.SchemaVersionV1 {
		return nil, fmt.Errorf("unsupported curated schema_version: %q", c.SchemaVersion)
	}
	if len(c.Models) == 0 {
		return nil, errors.New("curated config has no models")
	}
	for i, raw := range c.AutoProviders {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || len(p) > 64 || !providerPattern.MatchString(p) {
			return nil, fmt.Errorf("invalid auto_providers[%d]: %q", i, raw)
		}
	}
	return &c, nil
}

func loadUpstreams(cfg config, curated *curatedFile) (map[string]modelsDevProvider, map[string]json.RawMessage, error) {
	var mdev map[string]modelsDevProvider
	if needsModelsDev(curated) {
		raw, _, err := fetchResource(cfg.modelsDevURL, cfg.httpClient)
		if err != nil {
			return nil, nil, fmt.Errorf("fetch models.dev (%s): %w", cfg.modelsDevURL, err)
		}
		if err := json.Unmarshal(raw, &mdev); err != nil {
			return nil, nil, fmt.Errorf("decode models.dev JSON: %w", err)
		}
	}

	var liteLLM map[string]json.RawMessage
	if needsLiteLLM(curated) {
		raw, _, err := fetchResource(cfg.liteLLMURL, cfg.httpClient)
		if err != nil {
			return nil, nil, fmt.Errorf("fetch litellm (%s): %w", cfg.liteLLMURL, err)
		}
		if err := json.Unmarshal(raw, &liteLLM); err != nil {
			return nil, nil, fmt.Errorf("decode litellm JSON: %w", err)
		}
	}
	return mdev, liteLLM, nil
}

func needsModelsDev(c *curatedFile) bool {
	if len(c.AutoProviders) > 0 {
		return true
	}
	for _, m := range c.Models {
		if m.Upstream != nil && m.Upstream.ModelsDev != "" {
			return true
		}
	}
	return false
}

func needsLiteLLM(c *curatedFile) bool {
	if len(c.AutoProviders) > 0 {
		return true
	}
	for _, m := range c.Models {
		if m.Upstream != nil && m.Upstream.LiteLLM != "" {
			return true
		}
	}
	return false
}

func fetchResource(target string, client *http.Client) ([]byte, int, error) {
	if strings.HasPrefix(target, "file://") {
		u, err := url.Parse(target)
		if err != nil {
			return nil, 0, err
		}
		data, err := os.ReadFile(u.Path)
		if err != nil {
			return nil, 0, err
		}
		return data, http.StatusOK, nil
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		ctx, cancel := context.WithTimeout(context.Background(), defaultHTTPTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBytes+1))
		if err != nil {
			return nil, resp.StatusCode, err
		}
		if len(body) > maxUpstreamBytes {
			return nil, resp.StatusCode, fmt.Errorf("response exceeded %d byte limit", maxUpstreamBytes)
		}
		return body, resp.StatusCode, nil
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, 0, err
	}
	return data, http.StatusOK, nil
}

func loadBaseline(liveURL string, client *http.Client) (pack *intel.Pack, liveBytes []byte, label string) {
	if strings.TrimSpace(liveURL) != "" {
		raw, _, err := fetchResource(liveURL, client)
		if err == nil {
			if p, parseErr := intel.Parse(raw); parseErr == nil {
				return p, raw, fmt.Sprintf("live (%s, version %s)", liveURL, p.PackVersion)
			}
		}
	}
	emb := intel.Embedded()
	return emb, nil, fmt.Sprintf("embedded (version %s)", emb.PackVersion)
}

func lookupModelsDev(mdev map[string]modelsDevProvider, key string) (*modelsDevCost, error) {
	prov, modelID, ok := strings.Cut(key, "/")
	if !ok || prov == "" || modelID == "" {
		return nil, fmt.Errorf("invalid models_dev key %q (expected provider/model)", key)
	}
	p, ok := mdev[prov]
	if !ok {
		return nil, fmt.Errorf("provider %q not found", prov)
	}
	m, ok := p.Models[modelID]
	if !ok {
		return nil, fmt.Errorf("model %q not found under provider %q", modelID, prov)
	}
	if m.Cost == nil || m.Cost.Input == nil || m.Cost.Output == nil {
		return nil, errors.New("missing cost.input or cost.output")
	}
	return m.Cost, nil
}

func lookupLiteLLM(rawMap map[string]json.RawMessage, key string) (*liteLLMEntry, error) {
	raw, ok := rawMap[key]
	if !ok {
		return nil, fmt.Errorf("model %q not found", key)
	}
	var entry liteLLMEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("invalid entry JSON: %w", err)
	}
	if entry.InputCostPerToken == nil || entry.OutputCostPerToken == nil {
		return nil, errors.New("missing input_cost_per_token or output_cost_per_token")
	}
	return &entry, nil
}

func applyLiteLLMBatch(spec *outputModelSpec, entry *liteLLMEntry) {
	if entry == nil || entry.InputCostPerToken == nil || entry.InputCostPerTokenBatches == nil {
		return
	}
	stdIn := *entry.InputCostPerToken
	batchIn := *entry.InputCostPerTokenBatches
	if stdIn <= 0 || batchIn <= 0 || batchIn >= stdIn {
		return
	}
	disc := math.Round((1.0-batchIn/stdIn)*10000) / 100
	if disc > 0 && disc <= 100 {
		spec.SupportsBatch = true
		spec.BatchDiscountPct = &disc
	}
}
