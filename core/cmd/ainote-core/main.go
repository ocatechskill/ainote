package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/ainote/ainote/core/internal/ai"
	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/dictation"
	"github.com/ainote/ainote/core/internal/extension"
	"github.com/ainote/ainote/core/internal/filetranscribe"
	"github.com/ainote/ainote/core/internal/hotkeys"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/models"
	"github.com/ainote/ainote/core/internal/paths"
	"github.com/ainote/ainote/core/internal/providercatalog"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/providers"
	"github.com/ainote/ainote/core/internal/recording"
	"github.com/ainote/ainote/core/internal/secrets"
	"github.com/ainote/ainote/core/internal/settings"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
	"github.com/ainote/ainote/core/internal/tts"
)

const (
	coreVersion = "0.1.0-phase1a"
	protocolVer = ipc.Version
	coreName    = "ainote-core"
	extensionID = "com.ainote.core"
)

func main() {
	if err := run(); err != nil {
		logging.Error("core exiting with error: %v", err)
		_, _ = fmt.Fprintln(os.Stderr, coreName+":", err)
		os.Exit(1)
	}
}

func run() error {
	if logPath, err := paths.CoreLogFile(); err != nil {
		fmt.Fprintln(os.Stderr, coreName+": resolve log path:", err)
	} else if err := logging.Init(logPath); err != nil {
		fmt.Fprintln(os.Stderr, coreName+": init log:", err)
	}
	defer logging.Close()

	logging.Info("core starting version=%s go=%s os=%s/%s pid=%d", coreVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH, os.Getpid())

	hs, err := extension.ReadHandshake(os.Stdin)
	if err != nil {
		return err
	}
	// Never log NLToken or NLConnectToken.
	logging.Info("extension handshake received extensionId=%s", hs.NLExtensionID)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	router := ipc.NewRouter()
	var client *extension.Client

	client, err = extension.Dial(ctx, hs, func(event string, data json.RawMessage) {
		if event != extension.EventRequest {
			// Neutralino mirrors app-level events (clientConnect, windowRestore,
			// ...) to every extension socket; only core.request is ours.
			return
		}
		go handleRequest(ctx, client, router, data)
	})
	if err != nil {
		return err
	}
	defer client.Close()
	logging.Info("extension websocket connected; extensionId=%s", hs.NLExtensionID)

	recDir, err := paths.RecordingsDir()
	if err != nil {
		return err
	}
	if err := paths.EnsureDir(recDir); err != nil {
		return err
	}

	// Open the application database and apply migrations.
	dbPath, err := paths.DBPath()
	if err != nil {
		return err
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer db.Close()
	settingsSvc := settings.New(db)
	notesRepo := store.NewNoteRepository(db)
	providerCfgSvc := providerconfig.New(db)
	modelsSvc := models.New(db, 10*time.Minute)
	modelsSvc.RegisterHandlers(router)

	aiSvc := ai.New(func(event string, payload any) {
		_ = client.Emit(event, payload)
	}, modelsSvc, providerCfgSvc)
	aiSvc.RegisterHandlers(router)

	sttSvc := stt.NewService(providerCfgSvc)
	sttSvc.RegisterHandlers(router)

	ttsSvc, err := tts.NewService(providerCfgSvc)
	if err != nil {
		return fmt.Errorf("create tts service: %w", err)
	}
	ttsSvc.RegisterHandlers(router)

	logging.Info("store opened path=%s", dbPath)

	recordingSvc := recording.NewService(
		store.NewRecordingRepository(db),
		settingsSvc,
		recDir,
		func(event string, payload any) { _ = client.Emit(event, payload) },
	)
	recordingSvc.RegisterHandlers(router)

	// Dictation manager: capture -> chunker -> scheduler -> persisted
	// transcript segments + renderer events. Wires the recording PCM tap and
	// end hook internally.
	dictationSvc, err := dictation.NewManager(dictation.ManagerConfig{
		Recordings:  store.NewRecordingRepository(db),
		Transcripts: store.NewTranscriptRepository(db),
		Notes:       notesRepo,
		Recording:   recordingSvc,
		STT:         sttSvc,
		ProviderCfg: providerCfgSvc,
		Emit:        func(event string, payload any) { _ = client.Emit(event, payload) },
		Chunker:     dictation.DefaultChunkerConfig(),
		Scheduler: dictation.SchedulerConfig{
			Concurrency: 2,
			MaxRetries:  2,
			PromptChars: 600,
		},
		FinalizeTimeout: 3 * time.Minute,
		Now:             time.Now,
	})
	if err != nil {
		return fmt.Errorf("create dictation manager: %w", err)
	}
	dictationSvc.RegisterHandlers(router)

	// Crash recovery: list unfinished recordings and resolve user recover /
	// discard decisions. Emits recovery.found at startup.
	recoverySvc := dictation.NewRecovery(dictationSvc)
	recoverySvc.RegisterHandlers(router)

	// File transcription: import audio → text as a background job.
	fileTranscribeSvc := filetranscribe.NewService(
		store.NewRecordingRepository(db),
		store.NewTranscriptRepository(db),
		notesRepo,
		recordingSvc,
		sttSvc,
		providerCfgSvc,
		recDir,
		func(event string, payload any) { _ = client.Emit(event, payload) },
	)
	fileTranscribeSvc.RegisterHandlers(router)

	hotkeyManager := hotkeys.NewManager(func(action string) {
		logging.Info("hotkey triggered action=%s", action)
		_ = client.Emit("hotkey.triggered", map[string]any{
			"action": action,
			"at":     time.Now().UTC().Format(time.RFC3339Nano),
		})
	})
	hotkeyManager.RegisterDefaults()
	defer hotkeyManager.Close()
	for _, st := range hotkeyManager.Status() {
		if st.Registered {
			logging.Info("hotkey registered action=%s accelerator=%s", st.Action, st.Accelerator)
		} else {
			logging.Warn("hotkey registration failed action=%s accelerator=%s error=%s", st.Action, st.Accelerator, st.Error)
		}
	}

	registerHandlers(router, hotkeyManager, settingsSvc, notesRepo, providerCfgSvc, recDir)

	// Startup crash recovery scan: report unfinished recordings so the UI can
	// offer recovery. Pulled state (recovery.list) is the reliable source;
	// recovery.found is a best-effort push for clients already subscribed.
	recoveryItems, scanErr := recoverySvc.Scan()
	if scanErr != nil {
		logging.Warn("recovery scan failed: %v", scanErr)
	} else {
		recoverySvc.EmitFound(recoveryItems)
	}

	_ = client.Emit("core.ready", map[string]any{
		"coreVersion":  coreVersion,
		"protocol":     protocolVer,
		"hotkeys":      hotkeyManager.Status(),
		"recordingDir": recDir,
		"logFile":      logging.Path(),
	})

	logging.Info("core ready; waiting for requests")
	readErr := client.ReadLoop(ctx)
	logging.Info("extension connection closed: %v", readErr)
	// ReadLoop ending means the app is closing or the socket was lost. The process exits.
	return nil
}

func handleRequest(ctx context.Context, client *extension.Client, router *ipc.Router, data json.RawMessage) {
	var req ipc.Request
	if err := json.Unmarshal(data, &req); err != nil {
		_ = client.Respond(ipc.Response{OK: false, Error: ipc.Err(ipc.CodeBadRequest, "malformed request envelope")})
		return
	}
	resp := router.Dispatch(ctx, req)
	if err := client.Respond(resp); err != nil {
		logging.Warn("send response failed id=%s method=%s error=%v", req.ID, req.Method, err)
	}
}

func registerHandlers(router *ipc.Router, hotkeysMgr *hotkeys.Manager, settingsSvc *settings.Service, notesRepo *store.NoteRepository, providerCfgSvc *providerconfig.Service, recordingDir string) {
	router.Handle("app.ping", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		return map[string]any{
			"pong":        true,
			"coreVersion": coreVersion,
			"protocol":    protocolVer,
			"pid":         os.Getpid(),
			"at":          time.Now().UTC().Format(time.RFC3339Nano),
		}, nil
	})

	router.Handle("app.info", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		dataDir, _ := paths.DataDir()
		cacheDir, _ := paths.CacheDir()
		return map[string]any{
			"name":            coreName,
			"coreVersion":     coreVersion,
			"protocol":        protocolVer,
			"phase":           "phase1a",
			"goVersion":       runtime.Version(),
			"os":              runtime.GOOS,
			"arch":            runtime.GOARCH,
			"pid":             os.Getpid(),
			"dataDir":         dataDir,
			"cacheDir":        cacheDir,
			"logFile":         logging.Path(),
			"recordingDir":    recordingDir,
			"audioBackend":    "github.com/gen2brain/wasapi v0.1.1 (pure Go)",
			"keychainBackend": "github.com/zalando/go-keyring (Windows Credential Manager)",
			"extensionId":     extensionID,
		}, nil
	})

	router.Handle("hotkeys.status", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		return map[string]any{"hotkeys": hotkeysMgr.Status()}, nil
	})

	router.Handle("keychain.test", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		res, err := secrets.SelfTest()
		if err != nil {
			logging.Warn("keychain self-test failed: %v", err)
			return nil, ipc.ErrDetails(ipc.CodeKeychain, "Keychain round-trip test failed. See details.", res)
		}
		logging.Info("keychain self-test OK backend=%s latencyMs=%d", res.Backend, res.LatencyMs)
		return res, nil
	})

	router.Handle("audio.devices", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		devices, err := audio.ListDevices()
		if err != nil {
			msg := logging.Redact(err.Error())
			logging.Warn("list capture devices failed: %s", msg)
			return nil, ipc.Err(ipc.CodeMicUnavailable, "Could not list microphones: "+msg)
		}
		// Preferred capture device setting (audio.deviceId); empty means default.
		preferred := ""
		if v, err := settingsSvc.Get(recording.SettingDeviceID); err == nil {
			preferred = v
		}
		return map[string]any{"devices": devices, "preferredDeviceId": preferred}, nil
	})

	router.Handle("providers.smoke", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		smokeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		results := providers.RunSmoke(smokeCtx)
		okCount := 0
		for _, r := range results {
			if r.OK {
				okCount++
			}
		}
		logging.Info("provider smoke complete total=%d ok=%d", len(results), okCount)
		return map[string]any{
			"results":      results,
			"checkedAt":    time.Now().UTC().Format(time.RFC3339Nano),
			"recordingDir": recordingDir,
			"logFile":      filepath.Clean(logging.Path()),
		}, nil
	})

	router.Handle("settings.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid settings.get parameters")
		}
		if strings.TrimSpace(p.Key) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "key is required")
		}
		value, err := settingsSvc.Get(p.Key)
		if err != nil {
			if errors.Is(err, settings.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "setting not found: "+p.Key)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"key": p.Key, "value": value}, nil
	})

	router.Handle("settings.set", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid settings.set parameters")
		}
		if strings.TrimSpace(p.Key) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "key is required")
		}
		if err := settingsSvc.Set(p.Key, p.Value); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"key": p.Key, "value": p.Value}, nil
	})

	router.Handle("settings.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Prefix string `json:"prefix"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid settings.list parameters")
			}
		}
		keys, err := settingsSvc.Keys(p.Prefix)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"keys": keys, "prefix": p.Prefix}, nil
	})

	router.Handle("notes.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Archived *bool  `json:"archived"`
			Trashed  *bool  `json:"trashed"`
			Pinned   *bool  `json:"pinned"`
			Search   string `json:"search"`
			Limit    int    `json:"limit"`
			Offset   int    `json:"offset"`
			Sort     string `json:"sort"`
			SortDesc *bool  `json:"sortDesc"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.list parameters")
			}
		}
		filter := store.NoteFilter{
			Archived: p.Archived != nil && *p.Archived,
			Trashed:  p.Trashed != nil && *p.Trashed,
			Pinned:   p.Pinned,
			Search:   p.Search,
			Limit:    p.Limit,
			Offset:   p.Offset,
			Sort:     p.Sort,
			SortDesc: p.SortDesc != nil && *p.SortDesc,
		}
		if filter.Sort == "" {
			filter.Sort = "updated"
		}
		notes, err := notesRepo.List(filter)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		// Return lightweight summaries only. Sending full contentJson for every
		// note can exceed Neutralino's extension WebSocket frame limit once a
		// user has large notes; notes.get returns the full document on open.
		type noteSummary struct {
			ID                 string  `json:"id"`
			Title              string  `json:"title"`
			PlainText          string  `json:"plainText"`
			BaseRev            int64   `json:"baseRev"`
			IsPinned           bool    `json:"isPinned"`
			IsArchived         bool    `json:"isArchived"`
			IsTrashed          bool    `json:"isTrashed"`
			DictationSessionID *string `json:"dictationSessionId,omitempty"`
			CreatedAt          string  `json:"createdAt"`
			UpdatedAt          string  `json:"updatedAt"`
		}
		summaries := make([]noteSummary, 0, len(notes))
		for _, n := range notes {
			preview := strings.Join(strings.Fields(n.PlainText), " ")
			if runes := []rune(preview); len(runes) > 280 {
				preview = string(runes[:280]) + "…"
			}
			summaries = append(summaries, noteSummary{
				ID:                 n.ID,
				Title:              n.Title,
				PlainText:          preview,
				BaseRev:            n.BaseRev,
				IsPinned:           n.IsPinned,
				IsArchived:         n.IsArchived,
				IsTrashed:          n.IsTrashed,
				DictationSessionID: n.DictationSessionID,
				CreatedAt:          n.CreatedAt.Format(time.RFC3339Nano),
				UpdatedAt:          n.UpdatedAt.Format(time.RFC3339Nano),
			})
		}
		return map[string]any{"notes": summaries}, nil
	})

	router.Handle("notes.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.get parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		note, err := notesRepo.Get(p.ID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "note not found: "+p.ID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"note": note}, nil
	})

	router.Handle("notes.create", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Title              string  `json:"title"`
			ContentJSON        string  `json:"contentJson"`
			PlainText          string  `json:"plainText"`
			DictationSessionID *string `json:"dictationSessionId,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.create parameters")
		}
		note := &store.Note{
			Title:              p.Title,
			ContentJSON:        p.ContentJSON,
			PlainText:          p.PlainText,
			DictationSessionID: p.DictationSessionID,
		}
		if err := notesRepo.Create(note); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"note": note}, nil
	})

	router.Handle("notes.update", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID                 string  `json:"id"`
			Title              string  `json:"title"`
			ContentJSON        string  `json:"contentJson"`
			PlainText          string  `json:"plainText"`
			BaseRev            int64   `json:"baseRev"`
			IsPinned           bool    `json:"isPinned"`
			IsArchived         bool    `json:"isArchived"`
			IsTrashed          bool    `json:"isTrashed"`
			DictationSessionID *string `json:"dictationSessionId,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.update parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		note := &store.Note{
			ID:                 p.ID,
			Title:              p.Title,
			ContentJSON:        p.ContentJSON,
			PlainText:          p.PlainText,
			BaseRev:            p.BaseRev,
			IsPinned:           p.IsPinned,
			IsArchived:         p.IsArchived,
			IsTrashed:          p.IsTrashed,
			DictationSessionID: p.DictationSessionID,
		}
		if err := notesRepo.Update(note); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return nil, ipc.Err(ipc.CodeConflict, "note was modified by another client; please reload and try again")
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"note": note}, nil
	})

	router.Handle("notes.delete", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.delete parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		if err := notesRepo.SoftDelete(p.ID); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"id": p.ID}, nil
	})

	router.Handle("notes.restore", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.restore parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		if err := notesRepo.Restore(p.ID); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"id": p.ID}, nil
	})

	router.Handle("notes.search", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.search parameters")
		}
		if strings.TrimSpace(p.Query) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "query is required")
		}
		if p.Limit <= 0 {
			p.Limit = 50
		}
		notes, err := notesRepo.Search(p.Query, p.Limit)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"notes": notes}, nil
	})

	router.Handle("notes.export", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID     string `json:"id"`
			Format string `json:"format"` // "markdown", "txt", "json"
			Path   string `json:"path"`   // full destination path from os.showSaveDialog
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid notes.export parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		if strings.TrimSpace(p.Format) == "" {
			p.Format = "markdown"
		}
		if strings.TrimSpace(p.Path) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "path is required")
		}

		note, err := notesRepo.Get(p.ID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "note not found: "+p.ID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}

		var content string
		switch p.Format {
		case "txt":
			content = note.PlainText
		case "json":
			b, merr := json.MarshalIndent(note, "", "  ")
			if merr != nil {
				return nil, ipc.Err(ipc.CodeInternal, merr.Error())
			}
			content = string(b)
		default: // markdown
			title := note.Title
			if title == "" {
				title = "Untitled"
			}
			content = fmt.Sprintf("# %s\n\n%s\n\n---\n*Exported from AINote at %s*", title, note.PlainText, time.Now().UTC().Format(time.RFC3339))
		}

		if err := os.WriteFile(p.Path, []byte(content), 0o600); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, fmt.Sprintf("write export file: %v", err))
		}

		logging.Info("note exported id=%s format=%s path=%s", p.ID, p.Format, p.Path)
		return map[string]any{"id": p.ID, "format": p.Format, "path": p.Path, "bytes": len(content)}, nil
	})

	router.Handle("providers.presets", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		views, err := providerCfgSvc.Presets()
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"presets": views}, nil
	})

	router.Handle("providers.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		configs, err := providerCfgSvc.List()
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"configs": configs}, nil
	})

	router.Handle("providers.get", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.get parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		cfg, err := providerCfgSvc.Get(p.ID)
		if err != nil {
			if errors.Is(err, providerconfig.ErrNotFound) {
				return nil, ipc.Err(ipc.CodeNotFound, "provider config not found: "+p.ID)
			}
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"config": cfg}, nil
	})

	router.Handle("providers.create", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ProviderID string  `json:"providerId"`
			BaseURL    string  `json:"baseUrl"`
			APIKey     string  `json:"apiKey,omitempty"`
			ChatModel  *string `json:"chatModel,omitempty"`
			STTModel   *string `json:"sttModel,omitempty"`
			TTSModel   *string `json:"ttsModel,omitempty"`
			TTSVoice   *string `json:"ttsVoice,omitempty"`
			IsEnabled  *bool   `json:"isEnabled,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.create parameters")
		}
		isEnabled := true
		if p.IsEnabled != nil {
			isEnabled = *p.IsEnabled
		}
		cfg, err := providerCfgSvc.Create(providerconfig.CreateInput{
			ProviderID: p.ProviderID,
			BaseURL:    p.BaseURL,
			APIKey:     p.APIKey,
			ChatModel:  p.ChatModel,
			STTModel:   p.STTModel,
			TTSModel:   p.TTSModel,
			TTSVoice:   p.TTSVoice,
			IsEnabled:  isEnabled,
		})
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"config": cfg}, nil
	})

	router.Handle("providers.update", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID        string  `json:"id"`
			APIKey    *string `json:"apiKey,omitempty"`
			BaseURL   *string `json:"baseUrl,omitempty"`
			ChatModel *string `json:"chatModel,omitempty"`
			STTModel  *string `json:"sttModel,omitempty"`
			TTSModel  *string `json:"ttsModel,omitempty"`
			TTSVoice  *string `json:"ttsVoice,omitempty"`
			IsEnabled *bool   `json:"isEnabled,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.update parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		cfg, err := providerCfgSvc.Update(p.ID, providerconfig.UpdateInput{
			APIKey:    p.APIKey,
			BaseURL:   p.BaseURL,
			ChatModel: p.ChatModel,
			STTModel:  p.STTModel,
			TTSModel:  p.TTSModel,
			TTSVoice:  p.TTSVoice,
			IsEnabled: p.IsEnabled,
		})
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"config": cfg}, nil
	})

	router.Handle("providers.delete", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.delete parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		if err := providerCfgSvc.Delete(p.ID); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"id": p.ID}, nil
	})

	router.Handle("providers.test", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.test parameters")
		}
		if strings.TrimSpace(p.ID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "id is required")
		}
		msg, err := providerCfgSvc.TestConnection(ctx, p.ID)
		if err != nil {
			return nil, ipc.Err(ipc.CodeProviderUnavailable, err.Error())
		}
		logging.Info("provider connection test ok id=%s", p.ID)
		return map[string]any{"id": p.ID, "ok": true, "message": msg}, nil
	})

	router.Handle("providers.routes", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		routes, err := providerCfgSvc.ListTaskRoutes()
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"routes": routes}, nil
	})

	router.Handle("providers.route.set", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Task       string  `json:"task"`
			ProviderID string  `json:"providerId"`
			ModelID    *string `json:"modelId,omitempty"`
			VoiceID    *string `json:"voiceId,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.route.set parameters")
		}
		if strings.TrimSpace(p.Task) == "" || strings.TrimSpace(p.ProviderID) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "task and providerId are required")
		}
		if err := providerCfgSvc.SetTaskRoute(p.Task, p.ProviderID, p.ModelID, p.VoiceID); err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		return map[string]any{"task": p.Task, "providerId": p.ProviderID}, nil
	})

	router.Handle("providers.fortask", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var p struct {
			Capability string `json:"capability"` // e.g. "stt", "tts", "chat", "stt_streaming"
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, ipc.Err(ipc.CodeBadRequest, "invalid providers.fortask parameters")
			}
		}
		if strings.TrimSpace(p.Capability) == "" {
			return nil, ipc.Err(ipc.CodeBadRequest, "capability is required")
		}
		configs, err := providerCfgSvc.ProvidersForTask(p.Capability)
		if err != nil {
			return nil, ipc.Err(ipc.CodeInternal, err.Error())
		}
		// Enrich each provider with a mode label for STT capability:
		// "streaming" for providers with stt_streaming capability,
		// "chunked" otherwise.
		views := make([]map[string]any, 0, len(configs))
		for _, c := range configs {
			v := map[string]any{
				"id":         c.ID,
				"providerId": c.ProviderID,
				"baseUrl":    c.BaseURL,
				"chatModel":  c.ChatModel,
				"sttModel":   c.STTModel,
				"ttsModel":   c.TTSModel,
				"ttsVoice":   c.TTSVoice,
				"isEnabled":  c.IsEnabled,
				"hasKey":     c.HasKey,
				"keyHint":    c.KeyHint,
				"createdAt":  c.CreatedAt,
				"updatedAt":  c.UpdatedAt,
			}
			if p.Capability == providercatalog.CapSTT || p.Capability == providercatalog.CapSTTStreaming {
				preset := providercatalog.ByID(c.ProviderID)
				mode := "chunked"
				if preset != nil && preset.HasCapability(providercatalog.CapSTTStreaming) {
					mode = "streaming"
				}
				v["mode"] = mode
			}
			views = append(views, v)
		}
		return map[string]any{"capability": p.Capability, "providers": views}, nil
	})
}
