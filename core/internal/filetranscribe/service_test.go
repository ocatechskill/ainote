package filetranscribe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/providerconfig"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

func newTestService(t *testing.T) (*store.DB, *Service) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "ainote.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc := NewService(
		store.NewRecordingRepository(db),
		store.NewTranscriptRepository(db),
		store.NewNoteRepository(db),
		nil, nil,
		providerconfig.New(db),
		t.TempDir(),
		func(string, any) {},
	)
	return db, svc
}

func TestServiceCancelNotFound(t *testing.T) {
	_, svc := newTestService(t)
	if err := svc.Cancel("nonexistent"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound, got %v", err)
	}
}

func TestServiceGetNotFound(t *testing.T) {
	_, svc := newTestService(t)
	if _, err := svc.Get("nonexistent"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound, got %v", err)
	}
}

func TestResolveProviderNoProvider(t *testing.T) {
	_, svc := newTestService(t)
	_, err := svc.resolveProvider("", "", "")
	if err == nil {
		t.Fatal("expected error with no configured provider")
	}
	var ie *ipc.Error
	if !errors.As(err, &ie) || ie.Code != ipc.CodeNoProvider {
		t.Fatalf("expected E_NO_PROVIDER, got %v", err)
	}
}

func TestResolveProviderUnsupported(t *testing.T) {
	db, svc := newTestService(t)
	if _, err := db.Exec(`
		INSERT INTO provider_configs (id, provider_id, base_url, chat_model, stt_model, tts_model, tts_voice,
			is_enabled, has_key, key_hint, created_at, updated_at)
		VALUES ('nonexistent', 'nonexistent', 'https://example.com', NULL, NULL, NULL, NULL, 1, 1, 'v3', datetime('now'), datetime('now'))
	`); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	_, err := svc.resolveProvider("nonexistent", "", "")
	if err == nil {
		t.Fatal("expected error for unsupported provider")
	}
	var ie *ipc.Error
	if !errors.As(err, &ie) || ie.Code != ipc.CodeUnsupported {
		t.Fatalf("expected E_UNSUPPORTED, got %v", err)
	}
}

func TestBuildSegments(t *testing.T) {
	res := stt.Result{
		Text:       "hello world",
		DurationMs: 2000,
		Segments: []stt.Segment{
			{Start: 0, End: 1, Text: "hello"},
			{Start: 1, End: 2, Text: "world"},
		},
	}
	segs := buildSegments("tr-1", res, res.Text)
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(segs))
	}
	if segs[0].Text != "hello" || segs[1].Text != "world" {
		t.Fatalf("unexpected segment texts: %+v", segs)
	}
	if segs[0].Source != store.SegmentSourceBatch || segs[1].Source != store.SegmentSourceBatch {
		t.Fatalf("unexpected segment source: %+v", segs)
	}
}

func TestBuildSegmentsNoSegments(t *testing.T) {
	res := stt.Result{
		Text:       "just text",
		DurationMs: 1500,
	}
	segs := buildSegments("tr-1", res, res.Text)
	if len(segs) != 1 {
		t.Fatalf("expected 1 segment, got %d", len(segs))
	}
	if segs[0].Text != "just text" {
		t.Fatalf("unexpected text: %q", segs[0].Text)
	}
	if segs[0].EndMs != 1500 {
		t.Fatalf("unexpected endMs: %d", segs[0].EndMs)
	}
}

func TestNoteContentJSON(t *testing.T) {
	json := noteContentJSON("hello")
	if !strings.Contains(json, "hello") {
		t.Fatalf("json should contain text: %s", json)
	}
	if !strings.Contains(json, `"type":"doc"`) {
		t.Fatalf("json should be a doc: %s", json)
	}
}

func TestRunNoSTTService(t *testing.T) {
	_, svc := newTestService(t)
	srcPath := filepath.Join(t.TempDir(), "test.wav")
	if err := os.WriteFile(srcPath, []byte("fake-audio"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	_, err := svc.Run(context.Background(), RunInput{SourcePath: srcPath})
	if err == nil {
		t.Fatal("expected error when stt service is nil")
	}
}
