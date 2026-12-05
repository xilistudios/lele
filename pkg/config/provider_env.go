package config

import (
	"os"
	"strconv"
	"strings"
)

type providerEnvOverride struct {
	suffix string
	apply  func(*NamedProviderConfig, string)
}

var providerEnvOverrides = []providerEnvOverride{
	{suffix: "API_KEY", apply: func(p *NamedProviderConfig, value string) { p.APIKey = value }},
	{suffix: "API_BASE", apply: func(p *NamedProviderConfig, value string) { p.APIBase = value }},
	{suffix: "PROXY", apply: func(p *NamedProviderConfig, value string) { p.Proxy = value }},
	{suffix: "AUTH_METHOD", apply: func(p *NamedProviderConfig, value string) { p.AuthMethod = value }},
	{suffix: "CONNECT_MODE", apply: func(p *NamedProviderConfig, value string) { p.ConnectMode = value }},
	{suffix: "WEB_SEARCH", apply: applyWebSearchEnv},
}

func applyWebSearchEnv(p *NamedProviderConfig, value string) {
	enabled, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return
	}
	p.WebSearch = &enabled
}

func providerEnvVar(name, suffix string) string {
	var key strings.Builder
	key.WriteString("LELE_PROVIDERS_")
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			key.WriteRune(r)
			continue
		}
		key.WriteRune('_')
	}
	key.WriteString("_")
	key.WriteString(suffix)
	return key.String()
}

func (c *Config) applyProviderEnvOverrides() {
	if c.Providers == nil {
		c.Providers = &ProvidersConfig{}
	}
	c.Providers.ensureNamedDefaults()
	for name, provider := range c.Providers.Named {
		for _, override := range providerEnvOverrides {
			value, ok := os.LookupEnv(providerEnvVar(name, override.suffix))
			if !ok {
				continue
			}
			override.apply(&provider, value)
		}
		c.Providers.Named[name] = provider
	}
}
