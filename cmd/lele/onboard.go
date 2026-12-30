package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/xilistudios/lele/pkg/catalog"
	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/logger"
	"github.com/xilistudios/lele/pkg/tui"
)

var (
	stylePrompt   = lipgloss.NewStyle().Foreground(tui.AccentColor)
	styleHint     = lipgloss.NewStyle().Foreground(tui.CommentColor)
	styleNumber   = lipgloss.NewStyle().Foreground(tui.PurpleColor).Bold(true)
	styleOption   = lipgloss.NewStyle().Foreground(tui.Foreground)
	styleTitle    = lipgloss.NewStyle().Foreground(tui.PurpleColor).Bold(true)
	styleSubTitle = lipgloss.NewStyle().Foreground(tui.OrangeColor).Bold(true)
	styleSuccess  = lipgloss.NewStyle().Foreground(tui.SecondaryColor)
	styleWarning  = lipgloss.NewStyle().Foreground(tui.PrimaryColor)
	styleInfo     = lipgloss.NewStyle().Foreground(tui.CommentColor)
)

type providerInfo struct {
	name        string
	displayName string
	typeKey     string
	apiBase     string
	authHeader  string
	local       bool
}

func providerRegistry() []providerInfo {
	catalogBase := func(typ string) string {
		return catalog.DefaultAPIBaseByType(typ)
	}
	return []providerInfo{
		{name: "anthropic", displayName: "Anthropic (Claude)", typeKey: "anthropic", apiBase: "https://api.anthropic.com/v1", authHeader: "x-api-key"},
		{name: "openai", displayName: "OpenAI (GPT)", typeKey: "openai", apiBase: "https://api.openai.com/v1", authHeader: "Bearer"},
		{name: "openrouter", displayName: "OpenRouter", typeKey: "openrouter", apiBase: "https://openrouter.ai/api/v1", authHeader: "Bearer"},
		{name: "groq", displayName: "Groq", typeKey: "groq", apiBase: "https://api.groq.com/openai/v1", authHeader: "Bearer"},
		{name: "nanogpt", displayName: "NanoGPT", typeKey: "nanogpt", apiBase: "https://nano-gpt.com/api/v1", authHeader: "Bearer"},
		{name: "deepseek", displayName: "DeepSeek", typeKey: "deepseek", apiBase: "https://api.deepseek.com/v1", authHeader: "Bearer"},
		{name: "gemini", displayName: "Gemini (Google)", typeKey: "gemini", apiBase: "https://generativelanguage.googleapis.com/v1beta", authHeader: "Bearer"},
		{name: "zhipu", displayName: "Zhipu (GLM)", typeKey: "zhipu", apiBase: "https://open.bigmodel.cn/api/paas/v4", authHeader: "Bearer"},
		{name: "ollama", displayName: "Ollama (local)", typeKey: "ollama", apiBase: "http://localhost:11434/v1", authHeader: "Bearer", local: true},
		{name: "nvidia", displayName: "NVIDIA", typeKey: "nvidia", apiBase: "https://integrate.api.nvidia.com/v1", authHeader: "Bearer"},
		{name: "moonshot", displayName: "Moonshot (Kimi)", typeKey: "moonshot", apiBase: "https://api.moonshot.cn/v1", authHeader: "Bearer"},
		{name: "vllm", displayName: "VLLM", typeKey: "vllm", apiBase: "", authHeader: "Bearer"},
		{name: "shengsuanyun", displayName: "ShengSuanYun", typeKey: "shengsuanyun", apiBase: "https://router.shengsuanyun.com/api/v1", authHeader: "Bearer"},
		{name: "alibaba_coding_plan", displayName: "Alibaba Coding Plan", typeKey: "alibaba_coding_plan", apiBase: "https://coding-intl.dashscope.aliyuncs.com/v1", authHeader: "Bearer"},
		{name: "alibaba_token_plan", displayName: "Qwen Cloud Token Plan", typeKey: "alibaba_token_plan", apiBase: catalogBase("alibaba_token_plan"), authHeader: "Bearer"},
		{name: "alibaba_token_plan_cn", displayName: "Qwen Cloud Token Plan (CN)", typeKey: "alibaba_token_plan_cn", apiBase: catalogBase("alibaba_token_plan_cn"), authHeader: "Bearer"},
		{name: "github_copilot", displayName: "GitHub Copilot", typeKey: "github_copilot", apiBase: "localhost:4321", authHeader: "Bearer"},
		{name: "xai", displayName: "xAI (Grok)", typeKey: "xai", apiBase: catalogBase("xai"), authHeader: "Bearer"},
		{name: "nous", displayName: "Nous Portal", typeKey: "nous", apiBase: catalogBase("nous"), authHeader: "Bearer"},
		{name: "lmstudio", displayName: "LM Studio (local)", typeKey: "lmstudio", apiBase: catalogBase("lmstudio"), authHeader: "Bearer", local: true},
		{name: "stepfun", displayName: "StepFun", typeKey: "stepfun", apiBase: catalogBase("stepfun"), authHeader: "Bearer"},
		{name: "minimax", displayName: "MiniMax", typeKey: "minimax", apiBase: catalogBase("minimax"), authHeader: "Bearer"},
		{name: "vercel", displayName: "Vercel AI Gateway", typeKey: "vercel", apiBase: catalogBase("vercel"), authHeader: "Bearer"},
		{name: "opencode", displayName: "OpenCode Zen", typeKey: "opencode", apiBase: catalogBase("opencode"), authHeader: "Bearer"},
		{name: "opencode_go", displayName: "OpenCode Go", typeKey: "opencode_go", apiBase: catalogBase("opencode_go"), authHeader: "Bearer"},
		{name: "huggingface", displayName: "Hugging Face", typeKey: "huggingface", apiBase: catalogBase("huggingface"), authHeader: "Bearer"},
		{name: "novita", displayName: "NovitaAI", typeKey: "novita", apiBase: catalogBase("novita"), authHeader: "Bearer"},
		{name: "xiaomi", displayName: "Xiaomi MiMo", typeKey: "xiaomi", apiBase: catalogBase("xiaomi"), authHeader: "Bearer"},
		{name: "tencent_tokenhub", displayName: "Tencent TokenHub", typeKey: "tencent_tokenhub", apiBase: catalogBase("tencent_tokenhub"), authHeader: "Bearer"},
		{name: "arcee", displayName: "Arcee", typeKey: "arcee", apiBase: catalogBase("arcee"), authHeader: "Bearer"},
		{name: "gmi", displayName: "GMI Cloud", typeKey: "gmi", apiBase: catalogBase("gmi"), authHeader: "Bearer"},
		{name: "cerebras", displayName: "Cerebras", typeKey: "cerebras", apiBase: catalogBase("cerebras"), authHeader: "Bearer"},
		{name: "together", displayName: "Together AI", typeKey: "together", apiBase: catalogBase("together"), authHeader: "Bearer"},
		{name: "fireworks", displayName: "Fireworks", typeKey: "fireworks", apiBase: catalogBase("fireworks"), authHeader: "Bearer"},
		{name: "mistral", displayName: "Mistral", typeKey: "mistral", apiBase: catalogBase("mistral"), authHeader: "Bearer"},
		{name: "siliconflow", displayName: "SiliconFlow", typeKey: "siliconflow", apiBase: catalogBase("siliconflow"), authHeader: "Bearer"},
		{name: "perplexity", displayName: "Perplexity", typeKey: "perplexity", apiBase: catalogBase("perplexity"), authHeader: "Bearer"},
		{name: "ollama_cloud", displayName: "Ollama Cloud", typeKey: "ollama_cloud", apiBase: catalogBase("ollama_cloud"), authHeader: "Bearer"},
		{name: "kimi_for_coding", displayName: "Kimi For Coding", typeKey: "kimi_for_coding", apiBase: catalogBase("kimi_for_coding"), authHeader: "Bearer"},
		{name: "custom", displayName: "Custom (OpenAI-compatible)", typeKey: "", apiBase: "", authHeader: "Bearer"},
	}
}

func maskAPIKey(key string) string {
	if len(key) < 12 {
		return "***"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func printHelp() {
	fmt.Printf("%s v%s\n\n", tui.WelcomeLogo.Render("lele - Personal AI Assistant"), version)
	fmt.Printf("%s: %s\n\n", styleSubTitle.Render("Usage"), styleOption.Render("lele [-c|--config-dir <path>] <command>"))
	fmt.Println(styleTitle.Render("Commands:"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("onboard"), styleOption.Render("Initialize lele configuration and workspace"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("agent"), styleOption.Render("Interact with the agent directly"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("tui"), styleOption.Render("Interact with the agent via TUI"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("auth"), styleOption.Render("Manage authentication (login, logout, status)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("gateway"), styleOption.Render("Start lele gateway"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("web"), styleOption.Render("Start or stop the web app server"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("status"), styleOption.Render("Show lele status"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("cron"), styleOption.Render("Manage scheduled tasks"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("migrate"), styleOption.Render("Migrate from OpenClaw to Lele"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("skills"), styleOption.Render("Manage skills (install, list, remove)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("client"), styleOption.Render("Manage native channel clients (pair, list, remove)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("models"), styleOption.Render("Model catalog (refresh, list, providers)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("mcp"), styleOption.Render("Manage MCP servers (list, show, add, remove, auth, logout, test, edit)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("secrets"), styleOption.Render("Manage keyring secrets (list, show, get, set, update, remove, status)"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("update"), styleOption.Render("Update lele to the latest release"))
	fmt.Printf("  %-11s %s\n", styleNumber.Render("version"), styleOption.Render("Show version information"))
	fmt.Println()
	fmt.Println(styleTitle.Render("Agent control (requires a running lele gateway):"))
	fmt.Printf("  %-31s %s\n", styleNumber.Render("agent list [--json]"), styleOption.Render("List active sessions and their subagent tasks"))
	fmt.Printf("  %-31s %s\n", styleNumber.Render("agent stop <session|task-id> [-s <session>] [--turn]"), styleOption.Render("Stop a session tree, the current turn, or a subagent task"))
	fmt.Printf("  %-31s %s\n", styleNumber.Render("agent feedback <session|task-id> [-s <session>] <message>"), styleOption.Render("Send feedback to a running session or subagent"))
	fmt.Printf("  %-31s %s\n", styleNumber.Render("agent ask [-s <session>] <question>"), styleOption.Render("Ask a read-only question about a session"))
	fmt.Println()
	fmt.Println(styleTitle.Render("Agent run options:"))
	fmt.Printf("  %-31s %s\n", styleOption.Render("--agent <id>"), styleOption.Render("Run the session with the given agent"))
	fmt.Printf("  %-31s %s\n", styleOption.Render("--model <model>"), styleOption.Render("Run the session with the given model"))
	fmt.Printf("  %-31s %s\n", styleOption.Render("--path <dir>"), styleOption.Render("Change to <dir> before running (alias: --cwd)"))
}

func askYesNo(prompt string, defaultYes bool) bool {
	defaultHint := "y/N"
	if defaultYes {
		defaultHint = "Y/n"
	}
	fmt.Printf("%s %s: ", stylePrompt.Render(prompt), styleHint.Render("("+defaultHint+")"))

	var response string
	fmt.Scanln(&response)
	response = strings.ToLower(strings.TrimSpace(response))

	if response == "" {
		return defaultYes
	}
	return response == "y" || response == "yes"
}

func askString(prompt string, defaultVal string) string {
	var hint string
	if defaultVal != "" {
		hint = " " + styleHint.Render("["+defaultVal+"]")
	}
	fmt.Printf("%s%s: ", stylePrompt.Render(prompt), hint)

	var response string
	fmt.Scanln(&response)
	response = strings.TrimSpace(response)

	if response == "" {
		return defaultVal
	}
	return response
}

func askSelect(prompt string, options []string, defaultIdx int) int {
	fmt.Println(stylePrompt.Render(prompt))
	for i, opt := range options {
		fmt.Printf("  %s %s\n", styleNumber.Render(fmt.Sprintf("%d.", i+1)), styleOption.Render(opt))
	}

	defaultChoice := defaultIdx + 1
	fmt.Printf("Choice %s: ", styleHint.Render(fmt.Sprintf("[%d]", defaultChoice)))

	var response string
	fmt.Scanln(&response)
	response = strings.TrimSpace(response)

	if response == "" {
		return defaultIdx
	}

	var choice int
	fmt.Sscanf(response, "%d", &choice)
	if choice < 1 || choice > len(options) {
		return defaultIdx
	}
	return choice - 1
}

func askInt(prompt string, defaultVal int) int {
	fmt.Printf("%s %s: ", stylePrompt.Render(prompt), styleHint.Render(fmt.Sprintf("[%d]", defaultVal)))

	var response string
	fmt.Scanln(&response)
	response = strings.TrimSpace(response)

	if response == "" {
		return defaultVal
	}

	var result int
	fmt.Sscanf(response, "%d", &result)
	if result == 0 {
		return defaultVal
	}
	return result
}

func askFloat(prompt string, defaultVal float64) float64 {
	fmt.Printf("%s %s: ", stylePrompt.Render(prompt), styleHint.Render(fmt.Sprintf("[%g]", defaultVal)))

	var response string
	fmt.Scanln(&response)
	response = strings.TrimSpace(response)

	if response == "" {
		return defaultVal
	}

	var result float64
	fmt.Sscanf(response, "%f", &result)
	if result == 0 {
		return defaultVal
	}
	return result
}

func askSecret(prompt string) string {
	fmt.Printf("%s: ", stylePrompt.Render(prompt))

	reader := bufio.NewReader(os.Stdin)
	input, err := reader.ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSpace(input)
}

func validateProvider(providerType, apiKey, apiBase, authHeader string) bool {
	if apiKey == "" || apiBase == "" {
		return false
	}

	if strings.HasPrefix(apiBase, "localhost") || strings.HasPrefix(apiBase, "http://localhost") {
		return true
	}

	client := &http.Client{Timeout: 10 * time.Second}
	url := apiBase + "/models"

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return false
	}

	if authHeader == "x-api-key" {
		req.Header.Set("X-Api-Key", apiKey)
	} else {
		req.Header.Set("Authorization", authHeader+" "+apiKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	return resp.StatusCode == 200 || resp.StatusCode == 403
}

func configureModels(providerName string) map[string]config.ProviderModelConfig {
	models := make(map[string]config.ProviderModelConfig)

	for {
		alias := askString("  Alias name", "")
		if alias == "" {
			break
		}

		modelReal := askString("  Model", "")
		if modelReal == "" {
			break
		}

		vision := askYesNo("  Vision support?", true)

		modelCfg := config.ProviderModelConfig{
			Model:  modelReal,
			Vision: vision,
		}

		if askYesNo("  Configure context window?", false) {
			modelCfg.ContextWindow = askInt("  Context window", 8192)
		}

		models[alias] = modelCfg

		if !askYesNo("  Add another model?", false) {
			break
		}
	}

	return models
}

func configureProvider(cfg *config.Config, info providerInfo) {
	fmt.Printf("\n%s\n", styleSubTitle.Render(fmt.Sprintf("--- Configuring %s ---", info.displayName)))

	apiKey := ""
	if !info.local {
		apiKey = askSecret("API Key")
	}

	apiBase := askString("API Base", info.apiBase)

	proxy := ""
	if askYesNo("[Advanced] Configure proxy?", false) {
		proxy = askString("Proxy URL", "")
	}

	if apiKey != "" && apiBase != "" && !info.local {
		fmt.Print(styleInfo.Render("Validating API key... "))
		if validateProvider(info.typeKey, apiKey, apiBase, info.authHeader) {
			fmt.Println(styleSuccess.Render("✓ Valid"))
		} else {
			fmt.Println(styleWarning.Render("✗ Could not validate (warning)"))
		}
	}

	models := make(map[string]config.ProviderModelConfig)
	if askYesNo("Configure model aliases?", false) {
		models = configureModels(info.name)
	}

	named := config.NamedProviderConfig{
		Type: info.typeKey,
		ProviderConfig: config.ProviderConfig{
			APIKey:  apiKey,
			APIBase: apiBase,
			Proxy:   proxy,
		},
		Models: models,
	}

	if cfg.Providers.Named == nil {
		cfg.Providers.Named = make(map[string]config.NamedProviderConfig)
	}
	cfg.Providers.Named[info.name] = named

	switch info.typeKey {
	case "anthropic":
		cfg.Providers.Anthropic = named.ProviderConfig
	case "openai":
		cfg.Providers.OpenAI.ProviderConfig = named.ProviderConfig
	case "openrouter":
		cfg.Providers.OpenRouter = named.ProviderConfig
	case "groq":
		cfg.Providers.Groq = named.ProviderConfig
	case "deepseek":
		cfg.Providers.DeepSeek = named.ProviderConfig
	case "gemini":
		cfg.Providers.Gemini = named.ProviderConfig
	case "zhipu":
		cfg.Providers.Zhipu = named.ProviderConfig
	case "ollama":
		cfg.Providers.Ollama = named.ProviderConfig
	case "nvidia":
		cfg.Providers.Nvidia = named.ProviderConfig
	case "moonshot":
		cfg.Providers.Moonshot = named.ProviderConfig
	case "vllm":
		cfg.Providers.VLLM = named.ProviderConfig
	case "shengsuanyun":
		cfg.Providers.ShengSuanYun = named.ProviderConfig
	case "alibaba_coding_plan":
		cfg.Providers.AlibabaCodingPlan = named.ProviderConfig
	case "alibaba_token_plan":
		cfg.Providers.AlibabaTokenPlan = named.ProviderConfig
	case "alibaba_token_plan_cn":
		cfg.Providers.AlibabaTokenPlanCN = named.ProviderConfig
	case "github_copilot":
		cfg.Providers.GitHubCopilot = named.ProviderConfig
	case "nanogpt":
	}

	fmt.Println(styleSuccess.Render(fmt.Sprintf("✓ Provider %s configured", info.displayName)))
}

func configureProviders(cfg *config.Config) {
	fmt.Printf("\n%s\n", styleTitle.Render("=== Provider Configuration ==="))

	registry := providerRegistry()
	commonCount := 8
	allShown := false

	for {
		options := make([]string, 0, len(registry))
		for i := 0; i < commonCount; i++ {
			options = append(options, registry[i].displayName)
		}
		if !allShown {
			options = append(options, "[Show all providers]")
		} else {
			for i := commonCount; i < len(registry); i++ {
				options = append(options, registry[i].displayName)
			}
		}

		choice := askSelect("Select a provider to configure:", options, 1)

		if !allShown && choice == len(options)-1 {
			allShown = true
			continue
		}

		idx := choice
		if allShown && choice >= commonCount {
			idx = choice
		} else if choice >= commonCount {
			idx = commonCount + choice - len(options) + 1
		}

		if idx >= len(registry) {
			idx = len(registry) - 1
		}

		info := registry[idx]

		if info.name == "custom" {
			customName := askString("Provider name", "")
			if customName == "" {
				continue
			}
			info.name = strings.ToLower(customName)
			info.typeKey = info.name
			info.displayName = customName
		}

		configureProvider(cfg, info)

		if !askYesNo("\nConfigure another provider?", false) {
			break
		}
	}
}

func getConfiguredModels(cfg *config.Config) []string {
	models := []string{}
	for provName, named := range cfg.Providers.Named {
		if named.APIKey == "" && named.APIBase == "" {
			continue
		}
		for alias := range named.Models {
			models = append(models, provName+":"+alias)
		}
		if len(named.Models) == 0 && named.APIKey != "" {
			models = append(models, provName+"/default")
		}
	}
	return models
}

func selectModel(cfg *config.Config, prompt string, defaultVal string) string {
	models := getConfiguredModels(cfg)
	if len(models) == 0 {
		return askString(prompt, defaultVal)
	}

	options := models
	options = append(options, "[Enter manually]")

	choice := askSelect(prompt, options, 0)

	if choice == len(options)-1 {
		return askString("Model", defaultVal)
	}

	return models[choice]
}

func configureAgentDefaults(cfg *config.Config) {
	fmt.Printf("\n%s\n", styleTitle.Render("=== Agent Configuration ==="))

	defaultModel := "nanogpt:qwen3-5-397b-thinking"
	configuredModels := getConfiguredModels(cfg)
	if len(configuredModels) > 0 {
		defaultModel = configuredModels[0]
	}

	model := selectModel(cfg, "Default model", defaultModel)
	cfg.Agents.Defaults.Model = model

	if idx := strings.Index(model, ":"); idx > 0 {
		cfg.Agents.Defaults.Provider = model[:idx]
	}

	cfg.Agents.Defaults.MaxTokens = askInt("Max tokens", 8192)

	temp := askFloat("Temperature", 0.7)
	cfg.Agents.Defaults.Temperature = &temp

	cfg.Agents.Defaults.MaxToolIterations = askInt("Max tool iterations", 20)

	fmt.Println(styleSuccess.Render("✓ Agent defaults configured"))
}

func configureAdditionalAgents(cfg *config.Config) {
	if !askYesNo("\nAdd additional agents?", false) {
		return
	}

	agentNum := 1
	for {
		fmt.Printf("\n%s\n", styleSubTitle.Render(fmt.Sprintf("--- Agent %d ---", agentNum)))

		name := askString("Name", "")
		if name == "" {
			name = fmt.Sprintf("Agent %d", agentNum)
		}

		id := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
		id = askString("ID", id)

		model := selectModel(cfg, "Model", cfg.Agents.Defaults.Model)

		temp := askFloat("Temperature", *cfg.Agents.Defaults.Temperature)

		skills := []string{}
		if askYesNo("Add skills?", false) {
			for {
				skill := askString("Skill", "")
				if skill == "" {
					break
				}
				skills = append(skills, skill)
				if !askYesNo("Add another skill?", false) {
					break
				}
			}
		}

		agentCfg := config.AgentConfig{
			ID:          id,
			Name:        name,
			Model:       &config.AgentModelConfig{Primary: model},
			Temperature: &temp,
			Skills:      skills,
		}

		cfg.Agents.List = append(cfg.Agents.List, agentCfg)
		fmt.Println(styleSuccess.Render(fmt.Sprintf("✓ Agent %s configured", name)))

		if !askYesNo("\nAdd another agent?", false) {
			break
		}
		agentNum++
	}
}

func setWebUIEnabled(cfg *config.Config, enabled bool) {
	cfg.Channels.Web.Enabled = enabled
	cfg.Channels.Native.Enabled = enabled
}

func configureWebUI(cfg *config.Config, leleDir string) {
	fmt.Printf("\n%s\n", styleTitle.Render("=== Web UI Configuration ==="))

	setWebUIEnabled(cfg, true)
	cfg.Gateway.Port = askInt("Server port", 18790)

	fmt.Printf("\n%s\n", styleSuccess.Render(fmt.Sprintf("✓ Web UI will be served on port %d", cfg.Gateway.Port)))

	fmt.Println(styleSuccess.Render("✓ Native channel auto-enabled (required for Web UI)"))

	if askYesNo("[Advanced] Configure native channel?", false) {
		configureNativeAdvanced(cfg)
	}
}

func configureNativeAdvanced(cfg *config.Config) {
	fmt.Printf("\n%s\n", styleTitle.Render("=== Native Channel Configuration (Advanced) ==="))

	cfg.Channels.Native.Host = "127.0.0.1"
	cfg.Channels.Native.MaxClients = askInt("Max paired clients", 5)
	cfg.Channels.Native.TokenExpiryDays = askInt("Token expiry days", 30)

	fmt.Printf("\n%s\n", styleSuccess.Render("✓ Native channel configured"))
}

func maybeGeneratePIN(cfg *config.Config, leleDir string) {
	if !cfg.Channels.Web.Enabled {
		return
	}

	if !askYesNo("Generate pairing PIN?", true) {
		return
	}

	deviceName := askString("Device name", "Desktop")

	authMgr, cleanup, err := newClientAuthManager(cfg, leleDir)
	if err != nil {
		fmt.Printf("Error creating auth manager: %v\n", err)
		return
	}
	defer cleanup()

	pending, err := authMgr.GeneratePIN(deviceName)
	if err != nil {
		fmt.Printf("Error generating PIN: %v\n", err)
		return
	}

	fmt.Printf("\n%s\n", styleSuccess.Render("✓ Pairing PIN generated"))
	fmt.Printf("  PIN:     %s\n", styleNumber.Render(pending.PIN))
	fmt.Printf("  Expires: %s (%s)\n",
		pending.Expires.Format("15:04:05"),
		styleHint.Render(fmt.Sprintf("%d minutes", cfg.Channels.Native.PinExpiryMinutes)))
}

func maybeStartServices(cfg *config.Config) {
	if !cfg.Channels.Web.Enabled {
		return
	}

	serverPort := cfg.EffectiveServerPort()

	if !askYesNo("Start services now?", true) {
		fmt.Println(styleSubTitle.Render("\nTo start services manually:"))
		fmt.Println("  lele gateway")
		fmt.Printf("Then open %s\n", styleNumber.Render(fmt.Sprintf("http://127.0.0.1:%d", serverPort)))
		return
	}

	fmt.Printf("\n%s\n", styleInfo.Render("[+] Starting gateway..."))
	gatewayCmd := exec.Command("lele", "gateway")
	gatewayCmd.Start()

	time.Sleep(1 * time.Second)

	fmt.Printf("\n%s\n", styleSuccess.Render("✓ Gateway started"))
	fmt.Printf("\nOpen %s in your browser\n", styleNumber.Render(fmt.Sprintf("http://127.0.0.1:%d", serverPort)))
	fmt.Println(styleInfo.Render("Enter the PIN to connect your device."))
}

func printSummary(cfg *config.Config) {
	fmt.Printf("\n%s\n", styleTitle.Render("=== Configuration Summary ==="))

	fmt.Printf("\n%s\n", styleSubTitle.Render("Providers:"))
	for provName, named := range cfg.Providers.Named {
		if named.APIKey == "" && named.APIBase == "" {
			continue
		}
		keyDisplay := maskAPIKey(named.APIKey)
		if named.APIKey == "" {
			keyDisplay = "(no key)"
		}
		modelInfo := ""
		for alias, mc := range named.Models {
			modelInfo += fmt.Sprintf("%s -> %s", alias, mc.Model)
			if mc.Vision {
				modelInfo += " [vision]"
			}
			modelInfo += ", "
		}
		modelInfo = strings.TrimSuffix(modelInfo, ", ")
		if modelInfo == "" {
			modelInfo = "default"
		}
		fmt.Printf("  %s: %s (%s)\n", styleNumber.Render(provName), styleOption.Render(keyDisplay), styleHint.Render(modelInfo))
	}

	fmt.Printf("\n%s\n", styleSubTitle.Render("Agents:"))
	fmt.Printf("  default: %s, %s, temp %s\n",
		styleNumber.Render(cfg.Agents.Defaults.Model),
		styleHint.Render(fmt.Sprintf("%d tokens", cfg.Agents.Defaults.MaxTokens)),
		styleHint.Render(fmt.Sprintf("%g", *cfg.Agents.Defaults.Temperature)))
	for _, agent := range cfg.Agents.List {
		fmt.Printf("  %s: %s, temp %s\n",
			styleNumber.Render(agent.Name),
			styleOption.Render(agent.Model.Primary),
			styleHint.Render(fmt.Sprintf("%g", *agent.Temperature)))
	}

	fmt.Printf("\n%s\n", styleSubTitle.Render("Channels:"))
	fmt.Printf("  Web UI: %s\n", enabledLabel(cfg.Channels.Web.Enabled))
	fmt.Printf("  Native: %s\n", enabledLabel(cfg.Channels.Native.Enabled))

	fmt.Printf("\n%s\n", styleSubTitle.Render("Server:"))
	if cfg.Channels.Web.Enabled || cfg.Channels.Native.Enabled {
		serverPort := cfg.EffectiveServerPort()
		fmt.Printf("  port %s %s\n",
			styleNumber.Render(fmt.Sprintf("%d", serverPort)),
			styleHint.Render("(unified API + Web UI)"))
	} else {
		fmt.Printf("  %s\n", styleHint.Render("not serving (Web UI and native channel disabled)"))
	}
}

func enabledLabel(enabled bool) string {
	if enabled {
		return styleSuccess.Render("enabled")
	}
	return styleWarning.Render("disabled")
}

func onboard() {
	configPath := getConfigPath()

	if _, err := os.Stat(configPath); err == nil {
		fmt.Printf("Config already exists at %s\n", configPath)
		if !askYesNo("Overwrite?", false) {
			fmt.Println("Aborted.")
			return
		}
	}

	fmt.Printf("\n%s\n", styleTitle.Render("=== Lele Onboarding ==="))

	cfg := config.DefaultConfig()

	leleDir := config.GetLeleDir()

	configureProviders(cfg)

	configureAgentDefaults(cfg)
	configureAdditionalAgents(cfg)

	if askYesNo("\nEnable Web UI + native channel?", true) {
		configureWebUI(cfg, leleDir)
		maybeGeneratePIN(cfg, leleDir)
	} else {
		setWebUIEnabled(cfg, false)
	}

	printSummary(cfg)

	if !askYesNo("\nSave configuration?", true) {
		fmt.Println("Aborted.")
		return
	}

	if err := config.SaveMinimalConfig(configPath, cfg); err != nil {
		fmt.Println(styleWarning.Render(fmt.Sprintf("Error saving config: %v", err)))
		os.Exit(1)
	}

	workspace := cfg.WorkspacePath()
	createWorkspaceTemplates(workspace)

	logsPath := cfg.LogsPath()
	if err := os.MkdirAll(logsPath, 0755); err != nil {
		fmt.Println(styleWarning.Render(fmt.Sprintf("Warning: could not create logs directory: %v", err)))
	} else {
		currentDate := time.Now().Format("2006-01-02")
		for _, level := range []string{"info", "error"} {
			name, err := logger.LogFileName(level, currentDate)
			if err != nil {
				continue
			}
			if _, err := os.Create(filepath.Join(logsPath, name)); err != nil {
				fmt.Println(styleWarning.Render(fmt.Sprintf("Warning: could not create %s log file: %v", name, err)))
			}
		}
	}

	fmt.Printf("\n%s\n", tui.WelcomeLogo.Render("lele is ready!"))

	maybeStartServices(cfg)
}
