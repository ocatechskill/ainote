package dictation

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/stt"
)

// Task routing keys used to pick the default STT provider.
const (
	TaskLiveSTT = "live_stt"
	TaskFileSTT = "file_stt"
)

// TranscriberFactory builds a Transcriber for a provider id. Production uses
// stt.Service.Adapter; tests inject fakes without touching the OS keychain.
type TranscriberFactory func(providerID string) (Transcriber, error)

// sttTarget is a fully resolved transcription endpoint for one session/job.
type sttTarget struct {
	ProviderID  string
	ModelID     string
	Language    string
	Transcriber Transcriber
}

func (m *Manager) transcriberFor(providerID string) (Transcriber, error) {
	if m.adapterFactory != nil {
		return m.adapterFactory(providerID)
	}
	if m.stt == nil {
		return nil, ipc.Err(ipc.CodeInternal, "speech-to-text service is unavailable")
	}
	return m.stt.Adapter(providerID)
}

// resolveSTT picks the provider/model for a task. An explicit provider (and
// optional model/language) overrides the task route; when no route exists the
// first configured, enabled STT provider in priority order is used. Errors are
// normalized so the UI can offer the right next step (add provider, add key).
func (m *Manager) resolveSTT(providerOverride, modelOverride, languageOverride, task string) (sttTarget, error) {
	if m.providerCfg == nil {
		return sttTarget{}, ipc.Err(ipc.CodeInternal, "provider config service is unavailable")
	}
	providerID := strings.ToLower(strings.TrimSpace(providerOverride))
	modelOverride = strings.TrimSpace(modelOverride)
	language := strings.TrimSpace(languageOverride)

	var route *providerconfig.TaskRoute
	if r, err := m.providerCfg.GetTaskRoute(task); err == nil {
		route = r
	} else if !errors.Is(err, providerconfig.ErrRouteNotFound) {
		return sttTarget{}, ipc.Err(ipc.CodeInternal, "load task route: "+logging.Redact(err.Error()))
	}

	var cfg *providerconfig.ProviderConfig
	if providerID == "" && route != nil && strings.TrimSpace(route.ProviderID) != "" {
		providerID = strings.ToLower(strings.TrimSpace(route.ProviderID))
	}
	if providerID == "" {
		for _, id := range stt.SupportedProviders {
			c, err := m.providerCfg.Get(id)
			if err != nil {
				continue
			}
			if c.IsEnabled && c.HasKey {
				providerID = id
				cfg = c
				break
			}
		}
		if providerID == "" {
			return sttTarget{}, ipc.Err(ipc.CodeNoProvider, "No speech-to-text provider is configured. Add a provider in Settings → Providers.")
		}
	}
	if !isSupportedSTTProvider(providerID) {
		return sttTarget{}, ipc.Err(ipc.CodeUnsupported, fmt.Sprintf("speech-to-text is not supported for provider %q in this release", providerID))
	}
	if cfg == nil {
		c, err := m.providerCfg.Get(providerID)
		if err != nil {
			if errors.Is(err, providerconfig.ErrNotFound) {
				return sttTarget{}, ipc.Err(ipc.CodeNoProvider, fmt.Sprintf("Provider %q is not configured. Add it in Settings → Providers.", providerID))
			}
			return sttTarget{}, ipc.Err(ipc.CodeInternal, "load provider config: "+logging.Redact(err.Error()))
		}
		cfg = c
	}
	if !cfg.IsEnabled {
		return sttTarget{}, ipc.Err(ipc.CodeNoProvider, fmt.Sprintf("Provider %q is disabled. Enable it in Settings → Providers.", providerID))
	}
	if !cfg.HasKey {
		return sttTarget{}, ipc.Err(ipc.CodeNoKey, fmt.Sprintf("No API key is configured for provider %q. Add a key in Settings → Providers.", providerID))
	}

	model := modelOverride
	if model == "" && route != nil && strings.EqualFold(strings.TrimSpace(route.ProviderID), providerID) && route.ModelID != nil {
		model = strings.TrimSpace(*route.ModelID)
	}
	if model == "" && cfg.STTModel != nil {
		model = strings.TrimSpace(*cfg.STTModel)
	}
	if model == "" {
		if preset := providercatalog.ByID(providerID); preset != nil && len(preset.STTModels) > 0 {
			model = preset.STTModels[0]
		}
	}
	if model == "" {
		return sttTarget{}, ipc.Err(ipc.CodeBadRequest, fmt.Sprintf("No speech-to-text model is set for provider %q. Choose a model in Settings → Providers.", providerID))
	}

	tr, err := m.transcriberFor(providerID)
	if err != nil {
		return sttTarget{}, normalizeSTTError(err)
	}
	return sttTarget{ProviderID: providerID, ModelID: model, Language: language, Transcriber: tr}, nil
}

func isSupportedSTTProvider(providerID string) bool {
	for _, id := range stt.SupportedProviders {
		if strings.EqualFold(id, providerID) {
			return true
		}
	}
	return false
}

// normalizeSTTError maps adapter-construction failures to user-actionable
// error codes (E_NO_PROVIDER / E_NO_KEY / E_KEYCHAIN).
func normalizeSTTError(err error) error {
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		return ipc.Err(ipc.CodeInternal, logging.Redact(err.Error()))
	}
	lower := strings.ToLower(ie.Message)
	switch ie.Code {
	case ipc.CodeNotFound:
		return ipc.Err(ipc.CodeNoProvider, ie.Message+" — add it in Settings → Providers.")
	case ipc.CodeProviderUnavailable:
		switch {
		case strings.Contains(lower, "no api key"):
			return ipc.Err(ipc.CodeNoKey, ie.Message)
		case strings.Contains(lower, "disabled"):
			return ipc.Err(ipc.CodeNoProvider, ie.Message)
		case strings.Contains(lower, "keychain"):
			return ipc.Err(ipc.CodeKeychain, ie.Message)
		}
	}
	return ie
}
