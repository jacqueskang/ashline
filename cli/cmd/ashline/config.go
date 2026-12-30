package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

const defaultConfigFile = "ashline.toml"

// fileConfig defines project-level persistent defaults loaded from ashline.toml.
// CLI flags always take precedence over values specified here.
type fileConfig struct {
	Ignore           []string `toml:"ignore"`
	ExcludeProviders []string `toml:"exclude_providers"`
	OtelGenAI        *bool    `toml:"otel_genai"`
	OtelFeatureAttr  *string  `toml:"otel_feature_attr"`
	Offline          *bool    `toml:"offline"`
	Intel            *string  `toml:"intel"`
}

func loadConfig(explicitPath string) (fileConfig, bool, error) {
	var cfg fileConfig
	path := explicitPath
	if path == "" {
		if _, err := os.Stat(defaultConfigFile); err != nil {
			if os.IsNotExist(err) {
				return cfg, false, nil
			}
			return cfg, false, fmt.Errorf("failed to access %s: %w", defaultConfigFile, err)
		}
		path = defaultConfigFile
	} else {
		if _, err := os.Stat(path); err != nil {
			return cfg, false, fmt.Errorf("failed to load config %q: %w", path, err)
		}
	}

	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return cfg, false, fmt.Errorf("failed to parse config %q: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return cfg, false, fmt.Errorf("unknown key(s) in config %q: %s", path, strings.Join(keys, ", "))
	}
	return cfg, true, nil
}
