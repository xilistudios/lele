package config

import (
	"sort"
	"strings"
	"testing"
)

var builtInProviderEnvNames = map[string]string{
	"anthropic":             "LELE_PROVIDERS_ANTHROPIC_API_KEY",
	"openai":                "LELE_PROVIDERS_OPENAI_API_KEY",
	"openrouter":            "LELE_PROVIDERS_OPENROUTER_API_KEY",
	"groq":                  "LELE_PROVIDERS_GROQ_API_KEY",
	"zhipu":                 "LELE_PROVIDERS_ZHIPU_API_KEY",
	"vllm":                  "LELE_PROVIDERS_VLLM_API_KEY",
	"gemini":                "LELE_PROVIDERS_GEMINI_API_KEY",
	"nvidia":                "LELE_PROVIDERS_NVIDIA_API_KEY",
	"ollama":                "LELE_PROVIDERS_OLLAMA_API_KEY",
	"moonshot":              "LELE_PROVIDERS_MOONSHOT_API_KEY",
	"shengsuanyun":          "LELE_PROVIDERS_SHENGSUANYUN_API_KEY",
	"deepseek":              "LELE_PROVIDERS_DEEPSEEK_API_KEY",
	"github_copilot":        "LELE_PROVIDERS_GITHUB_COPILOT_API_KEY",
	"nanogpt":               "LELE_PROVIDERS_NANOGPT_API_KEY",
	"alibaba_coding_plan":   "LELE_PROVIDERS_ALIBABA_CODING_PLAN_API_KEY",
	"alibaba_token_plan":    "LELE_PROVIDERS_ALIBABA_TOKEN_PLAN_API_KEY",
	"alibaba_token_plan_cn": "LELE_PROVIDERS_ALIBABA_TOKEN_PLAN_CN_API_KEY",
	"zai_coding_plan":       "LELE_PROVIDERS_ZAI_CODING_PLAN_API_KEY",
	"modelark_coding_plan":  "LELE_PROVIDERS_MODELARK_CODING_PLAN_API_KEY",
}

func TestProviderEnvNameCoversEveryBuiltInProvider(t *testing.T) {
	names := make([]string, 0, len(builtInProviderEnvNames))
	for name := range builtInProviderEnvNames {
		names = append(names, name)
	}
	sort.Strings(names)

	registered := make([]string, 0, len(names))
	for name := range DefaultConfig().Providers.ListNamed() {
		registered = append(registered, name)
	}
	sort.Strings(registered)

	if strings.Join(registered, ",") != strings.Join(names, ",") {
		t.Fatalf("built-in providers = %v, want %v: a provider was added, renamed or removed without updating this table, which pins the env variable name of every built-in provider", registered, names)
	}

	for _, name := range names {
		t.Setenv(builtInProviderEnvNames[name], "sk-env-"+name)
	}

	cfg, err := LoadConfig(writeSaveFixture(t, `{}`))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	for _, name := range names {
		named, ok := cfg.Providers.GetNamed(name)
		if !ok {
			t.Fatalf("GetNamed(%s) reported no entry", name)
		}
		if named.APIKey != "sk-env-"+name {
			t.Errorf("%s: APIKey = %q, want the value of %s", name, named.APIKey, builtInProviderEnvNames[name])
		}
	}
}

func TestProviderEnvNameNormalisesSeparators(t *testing.T) {
	t.Setenv("LELE_PROVIDERS_MY_DOT_PROXY_API_KEY", "sk-env-dot")

	cfg, err := LoadConfig(writeSaveFixture(t, `{"providers":{"my.dot-proxy":{"type":"openai"}}}`))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	named, ok := cfg.Providers.GetNamed("my.dot-proxy")
	if !ok {
		t.Fatalf("GetNamed(my.dot-proxy) reported no entry: %v", cfg.Providers.ListNamed())
	}
	if named.APIKey != "sk-env-dot" {
		t.Fatalf("APIKey = %q, want the LELE_PROVIDERS_MY_DOT_PROXY_API_KEY value: dots and dashes become underscores", named.APIKey)
	}
}
