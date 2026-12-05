package config

import (
	"encoding/json"
	"os"
)

func LoadEditableDocument(path string) (*EditableDocument, *DocumentMetadata, error) {
	source, err := documentSourceConfig(path)
	if err != nil {
		return nil, nil, err
	}

	doc := editableDocumentFromConfig(source)
	secretsByPath := make(map[string]string)

	data, readErr := os.ReadFile(path)
	if readErr == nil {
		if err := overlaySecretsFromRaw(doc, data, secretsByPath); err != nil {
			return nil, nil, err
		}
	} else if !os.IsNotExist(readErr) {
		return nil, nil, readErr
	}

	doc = applyDefaults(doc)

	restartSections := detectRestartRequiredSections(doc)

	meta := &DocumentMetadata{
		ConfigPath:              path,
		Source:                  "file",
		CanSave:                 true,
		RestartRequiredSections: restartSections,
		SecretsByPath:           secretsByPath,
	}

	return doc, meta, nil
}

func documentSourceConfig(path string) (*Config, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return LoadConfig(path)
	case os.IsNotExist(err):
		return DefaultConfig(), nil
	default:
		return nil, err
	}
}

func overlaySecretsFromRaw(doc *EditableDocument, data []byte, secretsByPath map[string]string) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if channelsRaw, ok := raw["channels"]; ok {
		overlayChannelsWithPlaceholders(&doc.Channels, channelsRaw, "channels", secretsByPath)
	}
	if providersRaw, ok := raw["providers"]; ok {
		if err := overlayProvidersWithPlaceholders(doc.Providers, providersRaw, "providers", secretsByPath); err != nil {
			return err
		}
	}
	if toolsRaw, ok := raw["tools"]; ok {
		overlayToolsWithPlaceholders(&doc.Tools, toolsRaw, "tools", secretsByPath)
	}
	return nil
}
