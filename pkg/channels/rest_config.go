package channels

import (
	"encoding/json"
	"net/http"

	"github.com/xilistudios/lele/pkg/config"
	"github.com/xilistudios/lele/pkg/logger"
)

var validateEditableDocument = config.ValidateEditableDocument

func (n *NativeChannel) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	configPath := n.getConfigPath()

	doc, meta, err := config.LoadEditableDocument(configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load config: "+err.Error(), "config_load_failed")
		return
	}

	masked, err := doc.MaskedCopy()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to mask config: "+err.Error(), "config_mask_failed")
		return
	}

	writeJSON(w, http.StatusOK, ConfigResponse{
		Config: masked,
		Metadata: ConfigMetadata{
			ConfigPath:              meta.ConfigPath,
			Source:                  meta.Source,
			CanSave:                 meta.CanSave,
			RestartRequiredSections: meta.RestartRequiredSections,
			SecretsByPath:           meta.SecretsByPath,
		},
	})
}

func (n *NativeChannel) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	configPath := n.getConfigPath()

	var req ConfigUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error(), "body_invalid")
		return
	}

	body, err := json.Marshal(req.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload", "body_invalid")
		return
	}

	doc, _, err := config.LoadEditableDocument(configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load current config: "+err.Error(), "config_load_failed")
		return
	}
	storedSecrets := doc.SecretValues()
	if err := json.Unmarshal(body, doc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload: "+err.Error(), "body_invalid")
		return
	}
	if err := replaceDocumentMaps(doc, body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload: "+err.Error(), "body_invalid")
		return
	}
	doc.RestoreMaskedSecrets(storedSecrets)

	validationErrors := validateEditableDocument(doc)
	if len(validationErrors) > 0 {
		httpErrors := make([]ConfigError, len(validationErrors))
		for i, err := range validationErrors {
			httpErrors[i] = ConfigError{
				Path:    err.Path,
				Message: err.Message,
				Code:    err.Code,
			}
		}
		writeJSON(w, http.StatusUnprocessableEntity, ConfigUpdateResponse{
			Errors: httpErrors,
		})
		return
	}

	if _, err := doc.ToConfig(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "config validation failed: "+err.Error(), "config_invalid")
		return
	}

	if err := config.SaveEditableDocument(configPath, doc); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save config: "+err.Error(), "config_save_failed")
		return
	}

	if n.reloadConfig != nil {
		if err := n.reloadConfig(); err != nil {
			logger.WarnCF("native", "Runtime config reload after save failed", map[string]interface{}{
				"error": err.Error(),
			})
		}
	}

	reloaded, meta, err := config.LoadEditableDocument(configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reload config: "+err.Error(), "config_reload_failed")
		return
	}

	masked, err := reloaded.MaskedCopy()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to mask config: "+err.Error(), "config_mask_failed")
		return
	}

	writeJSON(w, http.StatusOK, ConfigUpdateResponse{
		Config: masked,
		Metadata: ConfigMetadata{
			ConfigPath:              meta.ConfigPath,
			Source:                  meta.Source,
			CanSave:                 meta.CanSave,
			RestartRequiredSections: meta.RestartRequiredSections,
			SecretsByPath:           meta.SecretsByPath,
		},
	})
}

type documentSections struct {
	Providers json.RawMessage `json:"providers"`
	Commands  json.RawMessage `json:"commands"`
	Session   json.RawMessage `json:"session"`
}

func replaceDocumentMaps(doc *config.EditableDocument, body []byte) error {
	var sections documentSections
	if err := json.Unmarshal(body, &sections); err != nil {
		return err
	}
	if len(sections.Providers) > 0 {
		var providers config.EditableProvidersConfig
		if err := json.Unmarshal(sections.Providers, &providers); err != nil {
			return err
		}
		doc.Providers = providers
	}
	if len(sections.Commands) > 0 {
		var commands map[string]config.CommandDefinition
		if err := json.Unmarshal(sections.Commands, &commands); err != nil {
			return err
		}
		doc.Commands = commands
	}
	if len(sections.Session) == 0 {
		return nil
	}
	var session struct {
		IdentityLinks json.RawMessage `json:"identity_links"`
	}
	if err := json.Unmarshal(sections.Session, &session); err != nil {
		return err
	}
	if len(session.IdentityLinks) == 0 {
		return nil
	}
	var links map[string][]string
	if err := json.Unmarshal(session.IdentityLinks, &links); err != nil {
		return err
	}
	doc.Session.IdentityLinks = links
	return nil
}

func (n *NativeChannel) handleValidateConfig(w http.ResponseWriter, r *http.Request) {
	configPath := n.getConfigPath()

	var req ConfigValidateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error(), "body_invalid")
		return
	}

	body, err := json.Marshal(req.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload", "body_invalid")
		return
	}

	var doc config.EditableDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload: "+err.Error(), "body_invalid")
		return
	}
	reloaded, _, err := config.LoadEditableDocument(configPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load current config: "+err.Error(), "config_load_failed")
		return
	}
	doc.RestoreMaskedSecrets(reloaded.SecretValues())

	validationErrors := validateEditableDocument(&doc)
	if _, err := doc.ToConfig(); err != nil {
		validationErrors = append(validationErrors, config.ValidationError{
			Path:    "config",
			Message: err.Error(),
			Code:    "config_invalid",
		})
	}

	if len(validationErrors) > 0 {
		httpErrors := make([]ConfigError, len(validationErrors))
		for i, err := range validationErrors {
			httpErrors[i] = ConfigError{
				Path:    err.Path,
				Message: err.Message,
				Code:    err.Code,
			}
		}
		writeJSON(w, http.StatusOK, ConfigValidateResponse{
			Valid:  false,
			Errors: httpErrors,
		})
		return
	}

	writeJSON(w, http.StatusOK, ConfigValidateResponse{
		Valid:  true,
		Errors: nil,
	})
}
