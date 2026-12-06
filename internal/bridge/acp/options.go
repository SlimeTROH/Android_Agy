package acp

import (
	"context"
	"fmt"
	"strings"

	"github.com/androidagy/androidagy/pkg/protocol"
)

type configOption struct {
	ID           string `json:"id"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"options"`
}

type sessionResult struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		Current   string `json:"currentModelId"`
		Available []struct {
			ID   string `json:"modelId"`
			Name string `json:"name"`
		} `json:"availableModels"`
	} `json:"models"`
	Modes struct {
		Current   string `json:"currentModeId"`
		Available []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"availableModes"`
	} `json:"modes"`
	ConfigOptions []configOption `json:"configOptions"`
}

const (
	modelOption  = "model"
	effortOption = "thought_level"
	modeOption   = "mode"
)

func (result sessionResult) lookup(id string) (configOption, bool) {
	for _, option := range result.ConfigOptions {
		if option.ID == id {
			return option, true
		}
	}
	return configOption{}, false
}

func (option configOption) has(value string) bool {
	for _, candidate := range option.Options {
		if candidate.Value == value {
			return true
		}
	}
	return false
}

func (result sessionResult) hasLegacyMode(mode string) bool {
	for _, candidate := range result.Modes.Available {
		if candidate.ID == mode {
			return true
		}
	}
	return false
}

func (result sessionResult) apply(summary *protocol.SessionSummary) {
	summary.Model = result.Models.Current
	summary.Mode = result.Modes.Current
	summary.AvailableModes = nil
	if option, ok := result.lookup(modeOption); ok {
		summary.Mode = option.CurrentValue
		for _, choice := range option.Options {
			if choice.Value != "" {
				summary.AvailableModes = append(summary.AvailableModes, choice.Value)
			}
		}
	} else {
		for _, choice := range result.Modes.Available {
			if choice.ID != "" {
				summary.AvailableModes = append(summary.AvailableModes, choice.ID)
			}
		}
	}
	summary.Effort = ""
	summary.AvailableEfforts = nil
	if option, ok := result.lookup(effortOption); ok {
		summary.Effort = option.CurrentValue
		for _, choice := range option.Options {
			if choice.Value != "" {
				summary.AvailableEfforts = append(summary.AvailableEfforts, choice.Value)
			}
		}
	}
	summary.AvailableModels = nil
	if option, ok := result.lookup(modelOption); ok {
		summary.Model = option.CurrentValue
		for _, available := range result.Models.Available {
			if available.ID == summary.Model+"-"+summary.Effort {
				summary.Model = available.ID
				break
			}
		}
		for _, choice := range option.Options {
			found := false
			for _, model := range result.Models.Available {
				base, _, valid := result.modelSelection(option, model.ID)
				if valid && base == choice.Value {
					summary.AvailableModels = append(summary.AvailableModels, modelInfo(model.ID, model.Name))
					found = true
				}
			}
			if !found && choice.Value != "" {
				summary.AvailableModels = append(summary.AvailableModels, modelInfo(choice.Value, choice.Name))
			}
		}
	}
	summary.ModelName = ""
	for _, choice := range summary.AvailableModels {
		if choice.ID == summary.Model {
			summary.ModelName = choice.Name
			return
		}
	}
}

func (s *session) preferences() sessionPreferences {
	if s.Preferences != nil {
		return *s.Preferences
	}
	// v1.3 persisted the engine settings directly on the summary.
	return sessionPreferences{Model: s.Summary.Model, Mode: s.Summary.Mode, Effort: s.Summary.Effort}
}

func (s *session) recordPreferences(input protocol.SessionUpdate) {
	preferences := s.preferences()
	if option(input.Model) != "" {
		preferences.Model = s.Summary.Model
		preferences.Effort = s.Summary.Effort
	}
	if option(input.Mode) != "" {
		preferences.Mode = s.Summary.Mode
	}
	if option(input.Effort) != "" {
		preferences.Effort = s.Summary.Effort
	}
	s.Preferences = &preferences
}

func modelInfo(id, name string) protocol.ModelInfo {
	if name == "" {
		name = id
	}
	return protocol.ModelInfo{ID: id, Name: name, Engine: protocol.EngineACP}
}

// agy models advertises identifiers with an effort suffix, while ACP sets the
// model and the effort as separate options.
func (result sessionResult) modelSelection(option configOption, value string) (model, effort string, ok bool) {
	if option.has(value) {
		return value, "", true
	}
	at := strings.LastIndexByte(value, '-')
	if at < 0 || !option.has(value[:at]) {
		return "", "", false
	}
	level := value[at+1:]
	for _, advertised := range result.Models.Available {
		if advertised.ID == value {
			return value[:at], level, true
		}
	}
	// Older CLI builds did not include the catalog on all responses. The
	// chosen model's thought_level option validates the suffix before use.
	switch level {
	case "low", "medium", "high", "xhigh", "max":
		return value[:at], level, true
	default:
		return "", "", false
	}
}

func configure(ctx context.Context, client *rpcClient, session *session, model, mode, effort string) error {
	if model != "" {
		option, ok := session.options.lookup(modelOption)
		if !ok {
			return fmt.Errorf("%w: this ACP installation does not advertise a model option", ErrInvalidInput)
		}
		base, level, valid := session.options.modelSelection(option, model)
		if !valid {
			return fmt.Errorf("%w: unknown ACP model %q", ErrInvalidInput, model)
		}
		model = base
		if effort == "" {
			effort = level
		}
	}
	if mode != "" {
		option, _ := session.options.lookup(modeOption)
		if !option.has(mode) && session.options.Modes.Current != mode && !session.options.hasLegacyMode(mode) {
			return fmt.Errorf("%w: unknown ACP mode %q", ErrInvalidInput, mode)
		}
	}
	for _, setting := range []struct {
		id    string
		value string
	}{{modelOption, model}, {effortOption, effort}, {modeOption, mode}} {
		if setting.value == "" {
			continue
		}
		current, ok := session.options.lookup(setting.id)
		if !ok || !current.has(setting.value) {
			if setting.id == modeOption {
				if err := setLegacyMode(ctx, client, session, setting.value); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("%w: unknown ACP %s option %q", ErrInvalidInput, setting.id, setting.value)
		}
		if current.CurrentValue == setting.value {
			continue
		}
		params := map[string]string{
			"sessionId": session.id, "configId": setting.id, "value": setting.value,
		}
		var updated sessionResult
		if err := client.call(ctx, "session/set_config_option", params, &updated); err != nil {
			return err
		}
		if len(updated.ConfigOptions) == 0 {
			return fmt.Errorf("ACP set_config_option returned no configOptions for %s", setting.id)
		}
		session.options.ConfigOptions = updated.ConfigOptions
		if setting.id == modeOption {
			session.options.Modes.Current = setting.value
		}
	}
	return nil
}

func setLegacyMode(ctx context.Context, client *rpcClient, session *session, mode string) error {
	if session.options.Modes.Current != mode {
		if !session.options.hasLegacyMode(mode) {
			return fmt.Errorf("%w: unknown ACP mode %q", ErrInvalidInput, mode)
		}
		params := map[string]string{"sessionId": session.id, "modeId": mode}
		if err := client.call(ctx, "session/set_mode", params, nil); err != nil {
			return err
		}
		session.options.Modes.Current = mode
	}
	// A hybrid response can advertise the active mode only in the legacy list.
	for i := range session.options.ConfigOptions {
		if session.options.ConfigOptions[i].ID == modeOption {
			session.options.ConfigOptions[i].CurrentValue = mode
			break
		}
	}
	return nil
}
