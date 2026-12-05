package config

import "encoding/json"

type secretField struct {
	path   string
	secret *SecretValue
}

// DocumentSecrets is what a masked document cannot hand back: the stored value of
// every secret-typed field, plus the stored value of every provider header, which
// the runtime treats as a credential (Authorization, X-Api-Key, a gateway token).
type DocumentSecrets struct {
	Fields  map[string]SecretValue
	Headers map[string]map[string]string
}

func (doc *EditableDocument) secretFields() []secretField {
	return []secretField{
		{"channels.telegram.token", &doc.Channels.Telegram.Token},
		{"channels.feishu.app_id", &doc.Channels.Feishu.AppID},
		{"channels.feishu.app_secret", &doc.Channels.Feishu.AppSecret},
		{"channels.feishu.encrypt_key", &doc.Channels.Feishu.EncryptKey},
		{"channels.feishu.verification_token", &doc.Channels.Feishu.VerificationToken},
		{"channels.discord.token", &doc.Channels.Discord.Token},
		{"channels.qq.app_id", &doc.Channels.QQ.AppID},
		{"channels.qq.app_secret", &doc.Channels.QQ.AppSecret},
		{"channels.dingtalk.client_id", &doc.Channels.DingTalk.ClientID},
		{"channels.dingtalk.client_secret", &doc.Channels.DingTalk.ClientSecret},
		{"channels.slack.bot_token", &doc.Channels.Slack.BotToken},
		{"channels.slack.app_token", &doc.Channels.Slack.AppToken},
		{"channels.line.channel_secret", &doc.Channels.LINE.ChannelSecret},
		{"channels.line.channel_access_token", &doc.Channels.LINE.ChannelAccessToken},
		{"channels.onebot.access_token", &doc.Channels.OneBot.AccessToken},
		{"tools.web.brave.api_key", &doc.Tools.Web.Brave.APIKey},
		{"tools.web.perplexity.api_key", &doc.Tools.Web.Perplexity.APIKey},
	}
}

func (doc *EditableDocument) forEachSecret(fn func(path string, sv *SecretValue)) {
	for _, field := range doc.secretFields() {
		fn(field.path, field.secret)
	}
	for name, provider := range doc.Providers {
		fn("providers."+name+".api_key", &provider.APIKey)
		// the callback writes through a pointer into the range copy, so the entry must be stored back
		doc.Providers[name] = provider
	}
}

func (doc *EditableDocument) SecretValues() DocumentSecrets {
	values := DocumentSecrets{
		Fields:  make(map[string]SecretValue),
		Headers: make(map[string]map[string]string),
	}
	doc.forEachSecret(func(path string, sv *SecretValue) {
		values.Fields[path] = *sv
	})
	for name, provider := range doc.Providers {
		if len(provider.Headers) == 0 {
			continue
		}
		headers := make(map[string]string, len(provider.Headers))
		for header, value := range provider.Headers {
			headers[header] = value
		}
		values.Headers[name] = headers
	}
	return values
}

func (doc *EditableDocument) MaskedCopy() (*EditableDocument, error) {
	masked, err := doc.deepCopy()
	if err != nil {
		return nil, err
	}
	masked.forEachSecret(func(_ string, sv *SecretValue) {
		if sv.EnvDefault != nil {
			sv.HasDefault = true
			sv.EnvDefault = nil
		}
		if sv.Mode != SecretModeLiteral || sv.Value == "" {
			return
		}
		sv.HasValue = true
		sv.Value = ""
	})
	for name, provider := range masked.Providers {
		if len(provider.Headers) == 0 {
			continue
		}
		provider.Headers = blankHeaderValues(provider.Headers)
		masked.Providers[name] = provider
	}
	return masked, nil
}

func (doc *EditableDocument) RestoreMaskedSecrets(stored DocumentSecrets) {
	doc.forEachSecret(func(path string, sv *SecretValue) {
		kept, ok := stored.Fields[path]
		if !ok {
			return
		}
		if sv.Mode == SecretModeEnv && sv.EnvDefault == nil && kept.EnvDefault != nil {
			sv.EnvDefault = kept.EnvDefault
			sv.HasDefault = true
		}
		if sv.Mode == SecretModeLiteral && sv.Value == "" && kept.Mode == SecretModeLiteral {
			sv.Value = kept.Value
			sv.HasValue = true
		}
	})
	for name, provider := range doc.Providers {
		kept, ok := stored.Headers[name]
		if !ok {
			continue
		}
		for header, value := range provider.Headers {
			if value != "" {
				continue
			}
			if keptValue := kept[header]; keptValue != "" {
				provider.Headers[header] = keptValue
			}
		}
	}
}

func blankHeaderValues(headers map[string]string) map[string]string {
	blanked := make(map[string]string, len(headers))
	for header := range headers {
		blanked[header] = ""
	}
	return blanked
}

func (doc *EditableDocument) deepCopy() (*EditableDocument, error) {
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var copy EditableDocument
	if err := json.Unmarshal(encoded, &copy); err != nil {
		return nil, err
	}
	return &copy, nil
}
