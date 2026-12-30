package dictation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ainote/ainote/core/internal/audio"
	"github.com/ainote/ainote/core/internal/ipc"
	"github.com/ainote/ainote/core/internal/logging"
	"github.com/ainote/ainote/core/internal/store"
	"github.com/ainote/ainote/core/internal/stt"
)

// EventRecoveryFound is emitted at startup when unfinished recordings exist.
const EventRecoveryFound = "recovery.found"

// Recovery actions accepted by recovery.resolve.
const (
	RecoveryActionRecover = "recover"
	RecoveryActionDiscard = "discard"

	defaultMaxUploadBytes = 25 << 20
)

// Recovery finds recordings left unfinished by a crash and, on user action,
// retranscribes or discards them. Audio is never deleted until the user
// explicitly resolves an item with action "discard".
type Recovery struct {
	manager     *Manager
	recordings  *store.RecordingRepository
	transcripts *store.TranscriptRepository
	notes       *store.NoteRepository
	emit        EmitFunc
	now         func() time.Time
}

// NewRecovery creates a recovery service bound to a dictation manager (for
// provider resolution and active-session checks).
func NewRecovery(m *Manager) *Recovery {
	return &Recovery{
		manager:     m,
		recordings:  m.recordings,
		transcripts: m.transcripts,
		notes:       m.notes,
		emit:        m.emit,
		now:         m.now,
	}
}

// RecoveryItem describes an unfinished recording found on disk.
type RecoveryItem struct {
	RecordingID string  `json:"recordingId"`
	NoteID      *string `json:"noteId,omitempty"`
	Kind        string  `json:"kind"`
	FilePath    string  `json:"filePath"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"createdAt"`
	EndedAt     *string `json:"endedAt,omitempty"`
	DurationMs  int64   `json:"durationMs"`
	Bytes       int64   `json:"bytes"`
	DataBytes   int64   `json:"dataBytes,omitempty"`
	Valid       bool    `json:"valid"`
	CanRecover  bool    `json:"canRecover"`
	NeedsRepair bool    `json:"needsRepair,omitempty"`
	Error       string  `json:"error,omitempty"`
}

// RecoveryResolveInput is the input for recovery.resolve.
type RecoveryResolveInput struct {
	RecordingID string  `json:"recordingId"`
	Action      string  `json:"action"` // "recover" | "discard"
	NoteID      *string `json:"noteId,omitempty"`
	NewNote     *bool   `json:"newNote,omitempty"`
	ProviderID  string  `json:"providerId,omitempty"`
	ModelID     string  `json:"modelId,omitempty"`
	Language    string  `json:"language,omitempty"`
}

// RecoveryResolveOutput is returned by recovery.resolve.
type RecoveryResolveOutput struct {
	RecordingID  string `json:"recordingId"`
	Action       string `json:"action"`
	Recovered    bool   `json:"recovered,omitempty"`
	Discarded    bool   `json:"discarded,omitempty"`
	NoteID       string `json:"noteId,omitempty"`
	CreatedNote  bool   `json:"createdNote,omitempty"`
	TranscriptID string `json:"transcriptId,omitempty"`
	SegmentCount int    `json:"segmentCount,omitempty"`
	Text         string `json:"text,omitempty"`
	ProviderID   string `json:"providerId,omitempty"`
	ModelID      string `json:"modelId,omitempty"`
	Language     string `json:"language,omitempty"`
	WAVRepaired  bool   `json:"wavRepaired,omitempty"`
	DurationMs   int64  `json:"durationMs,omitempty"`
}

// RegisterHandlers registers recovery.list and recovery.resolve.
func (r *Recovery) RegisterHandlers(router *ipc.Router) {
	router.Handle("recovery.list", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		items, err := r.Scan()
		if err != nil {
			return nil, asIPCError(err)
		}
		return map[string]any{"items": items}, nil
	})

	router.Handle("recovery.resolve", func(ctx context.Context, params json.RawMessage) (any, *ipc.Error) {
		var in RecoveryResolveInput
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, ipc.Err(ipc.CodeBadRequest, "invalid recovery.resolve parameters")
		}
		out, err := r.Resolve(ctx, in)
		if err != nil {
			return nil, asIPCError(err)
		}
		return out, nil
	})
}

// Scan lists unfinished recordings (status recording/transcribing) that are
// not currently being captured, inspecting each WAV without modifying it.
func (r *Recovery) Scan() ([]RecoveryItem, error) {
	rows, err := r.recordings.ListUnfinished()
	if err != nil {
		return nil, ipc.Err(ipc.CodeInternal, "list unfinished recordings: "+logging.Redact(err.Error()))
	}
	items := make([]RecoveryItem, 0, len(rows))
	for _, rec := range rows {
		if r.manager != nil && r.manager.isActive(rec.ID) {
			continue
		}
		items = append(items, r.inspect(rec))
	}
	return items, nil
}

// EmitFound emits recovery.found when at least one unfinished recording exists.
func (r *Recovery) EmitFound(items []RecoveryItem) {
	if r.emit == nil || len(items) == 0 {
		return
	}
	r.emit(EventRecoveryFound, map[string]any{
		"count": len(items),
		"items": items,
	})
}

func (r *Recovery) inspect(rec *store.Recording) RecoveryItem {
	item := RecoveryItem{
		RecordingID: rec.ID,
		NoteID:      rec.NoteID,
		Kind:        rec.Kind,
		FilePath:    rec.FilePath,
		Status:      rec.Status,
		CreatedAt:   rec.CreatedAt,
		EndedAt:     rec.EndedAt,
		DurationMs:  rec.DurationMs,
		Bytes:       rec.Bytes,
	}
	insp, err := audio.InspectCanonicalWAV(rec.FilePath)
	if err != nil {
		item.Error = logging.Redact(err.Error())
		return item
	}
	item.Valid = true
	item.NeedsRepair = insp.NeedsRepair
	item.DataBytes = insp.DataBytes
	item.DurationMs = insp.DurationMs
	item.Bytes = insp.SizeBytes
	item.CanRecover = insp.DataBytes > 0
	if !item.CanRecover {
		item.Error = "audio file contains no audio data"
	}
	return item
}

// Resolve handles a user decision for an unfinished recording.
func (r *Recovery) Resolve(ctx context.Context, in RecoveryResolveInput) (RecoveryResolveOutput, error) {
	recordingID := strings.TrimSpace(in.RecordingID)
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if recordingID == "" {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeBadRequest, "recordingId is required")
	}
	if action != RecoveryActionRecover && action != RecoveryActionDiscard {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeBadRequest, `action must be "recover" or "discard"`)
	}
	rec, err := r.recordings.Get(recordingID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return RecoveryResolveOutput{}, ipc.Err(ipc.CodeNotFound, "recording not found: "+recordingID)
		}
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "load recording: "+logging.Redact(err.Error()))
	}
	if r.manager != nil && r.manager.isActive(rec.ID) {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeConflict, "recording is currently being captured.")
	}
	if rec.Status != store.RecordingStatusRecording && rec.Status != store.RecordingStatusTranscribing {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeConflict, fmt.Sprintf("recording %s is not awaiting recovery (status: %s)", rec.ID, rec.Status))
	}
	if action == RecoveryActionDiscard {
		return r.discard(rec)
	}
	return r.recover(ctx, rec, in)
}

func (r *Recovery) discard(rec *store.Recording) (RecoveryResolveOutput, error) {
	// The user explicitly confirmed discard. Delete the audio first so a
	// failed delete never leaves an orphaned file with no metadata row.
	if err := os.Remove(rec.FilePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "delete recording audio: "+logging.Redact(err.Error()))
	}
	if err := r.transcripts.DeleteByRecording(rec.ID); err != nil {
		logging.Warn("recovery: delete transcripts failed recordingId=%s error=%v", rec.ID, err)
	}
	if err := r.recordings.Delete(rec.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "delete recording metadata: "+logging.Redact(err.Error()))
	}
	logging.Info("recovery: discarded unfinished recordingId=%s", rec.ID)
	return RecoveryResolveOutput{RecordingID: rec.ID, Action: RecoveryActionDiscard, Discarded: true}, nil
}

func (r *Recovery) recover(ctx context.Context, rec *store.Recording, in RecoveryResolveInput) (RecoveryResolveOutput, error) {
	// 1. Validate and repair the unfinished WAV from the crashed session.
	dataBytes, repaired, err := audio.RepairCanonicalWAV(rec.FilePath)
	if err != nil {
		return RecoveryResolveOutput{}, ipc.ErrDetails(ipc.CodeDecode, "Recovered audio is not a valid WAV file: "+logging.Redact(err.Error()), map[string]any{"recordingId": rec.ID})
	}
	fileBytes, err := os.ReadFile(rec.FilePath)
	if err != nil {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "read recovered audio: "+logging.Redact(err.Error()))
	}

	// 2. Resolve the current file-STT provider (or the caller's override).
	if r.manager == nil {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "dictation manager is unavailable")
	}
	target, err := r.manager.resolveSTT(in.ProviderID, in.ModelID, in.Language, TaskFileSTT)
	if err != nil {
		return RecoveryResolveOutput{}, err
	}

	// 3. Enforce the provider upload cap before calling it.
	limit := stt.LimitsFor(target.ProviderID).MaxUploadBytes
	if limit <= 0 {
		limit = defaultMaxUploadBytes
	}
	if int64(len(fileBytes)) > limit {
		return RecoveryResolveOutput{}, ipc.ErrDetails(ipc.CodeFileTooLarge,
			fmt.Sprintf("Recovered audio is too large for a single transcription request (%d bytes; provider limit %d bytes).", len(fileBytes), limit),
			map[string]any{"bytes": len(fileBytes), "maxUploadBytes": limit, "providerId": target.ProviderID})
	}

	// 4. Transcribe the saved audio.
	res, err := target.Transcriber.Transcribe(ctx, stt.Request{
		Audio:    fileBytes,
		Filename: filepath.Base(rec.FilePath),
		Model:    target.ModelID,
		Language: target.Language,
	})
	if err != nil {
		code, msg := failureError(&Failure{Err: err})
		return RecoveryResolveOutput{}, ipc.ErrDetails(code, msg, map[string]any{
			"recordingId": rec.ID,
			"providerId":  target.ProviderID,
			"modelId":     target.ModelID,
		})
	}
	text := strings.TrimSpace(res.Text)
	durationMs := canonicalDurationMs(dataBytes)

	// 5. Append the transcript to an existing note or create a new one under a
	// dated "Recovered recording" heading.
	heading := "Recovered recording — " + r.now().Format("2006-01-02 15:04")
	noteText := text
	if noteText == "" {
		noteText = "(No speech detected in the recovered audio.)"
	}
	noteID, createdNote, err := r.attachToNote(rec, in, heading, noteText)
	if err != nil {
		return RecoveryResolveOutput{}, err
	}

	language := target.Language
	if language == "" && res.Language != "" {
		language = res.Language
	}
	tr := &store.Transcript{
		ID:          uuid.NewString(),
		RecordingID: rec.ID,
		NoteID:      &noteID,
		ProviderID:  &target.ProviderID,
		ModelID:     &target.ModelID,
		Status:      store.TranscriptStatusDone,
	}
	if language != "" {
		l := language
		tr.Language = &l
	}
	if err := r.transcripts.Create(tr); err != nil {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "save recovered transcript: "+logging.Redact(err.Error()))
	}
	segments := buildRecoverySegments(tr.ID, res, text, durationMs)
	for _, seg := range segments {
		if err := r.transcripts.AppendSegment(seg); err != nil {
			logging.Warn("recovery: append segment failed transcriptId=%s error=%v", tr.ID, err)
		}
	}

	// 6. Recording row: counts/times, provider/model, note link, then ready.
	endedAt := r.now().UTC().Format(time.RFC3339Nano)
	if err := r.recordings.Finalize(rec.ID, int64(44)+dataBytes, durationMs, endedAt, "", ""); err != nil {
		logging.Warn("recovery: finalize recording failed recordingId=%s error=%v", rec.ID, err)
	}
	if err := r.recordings.SetNoteID(rec.ID, &noteID); err != nil {
		logging.Warn("recovery: link recording note failed recordingId=%s error=%v", rec.ID, err)
	}
	if err := r.recordings.SetTranscriptionInfo(rec.ID, target.ProviderID, target.ModelID, language); err != nil {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "update recording: "+logging.Redact(err.Error()))
	}
	if err := r.recordings.SetStatus(rec.ID, store.RecordingStatusReady); err != nil {
		return RecoveryResolveOutput{}, ipc.Err(ipc.CodeInternal, "mark recording ready: "+logging.Redact(err.Error()))
	}

	logging.Info("recovery: recovered recordingId=%s transcriptId=%s noteId=%s createdNote=%v segments=%d repaired=%v provider=%s",
		rec.ID, tr.ID, noteID, createdNote, len(segments), repaired, target.ProviderID)
	return RecoveryResolveOutput{
		RecordingID:  rec.ID,
		Action:       RecoveryActionRecover,
		Recovered:    true,
		NoteID:       noteID,
		CreatedNote:  createdNote,
		TranscriptID: tr.ID,
		SegmentCount: len(segments),
		Text:         text,
		ProviderID:   target.ProviderID,
		ModelID:      target.ModelID,
		Language:     language,
		WAVRepaired:  repaired,
		DurationMs:   durationMs,
	}, nil
}

func (r *Recovery) attachToNote(rec *store.Recording, in RecoveryResolveInput, heading, text string) (noteID string, created bool, err error) {
	if r.notes == nil {
		return "", false, ipc.Err(ipc.CodeInternal, "note store is unavailable")
	}
	explicitID := ""
	if in.NoteID != nil {
		explicitID = strings.TrimSpace(*in.NoteID)
	}
	forceNew := in.NewNote != nil && *in.NewNote
	if !forceNew && explicitID != "" {
		n, gerr := r.notes.Get(explicitID)
		if gerr != nil {
			if errors.Is(gerr, store.ErrNotFound) {
				return "", false, ipc.Err(ipc.CodeNotFound, "note not found: "+explicitID)
			}
			return "", false, ipc.Err(ipc.CodeInternal, "load note: "+logging.Redact(gerr.Error()))
		}
		if uerr := r.appendToNote(n, heading, text); uerr != nil {
			return "", false, uerr
		}
		return n.ID, false, nil
	}
	if !forceNew && rec.NoteID != nil && strings.TrimSpace(*rec.NoteID) != "" {
		if n, gerr := r.notes.Get(*rec.NoteID); gerr == nil && !n.IsTrashed {
			if uerr := r.appendToNote(n, heading, text); uerr != nil {
				return "", false, uerr
			}
			return n.ID, false, nil
		}
	}
	doc, plain := appendRecoveredContent("", "", heading, text)
	note := &store.Note{Title: heading, ContentJSON: doc, PlainText: plain}
	if cerr := r.notes.Create(note); cerr != nil {
		return "", false, ipc.Err(ipc.CodeInternal, "create recovered note: "+logging.Redact(cerr.Error()))
	}
	return note.ID, true, nil
}

func (r *Recovery) appendToNote(n *store.Note, heading, text string) error {
	cur := n
	for attempt := 0; attempt < 2; attempt++ {
		upd := *cur
		upd.ContentJSON, upd.PlainText = appendRecoveredContent(cur.ContentJSON, cur.PlainText, heading, text)
		uerr := r.notes.Update(&upd)
		if uerr == nil {
			*n = upd
			return nil
		}
		if !errors.Is(uerr, store.ErrConflict) {
			return ipc.Err(ipc.CodeInternal, "update note: "+logging.Redact(uerr.Error()))
		}
		fresh, gerr := r.notes.Get(cur.ID)
		if gerr != nil {
			return ipc.Err(ipc.CodeInternal, "reload note: "+logging.Redact(gerr.Error()))
		}
		cur = fresh
	}
	return ipc.Err(ipc.CodeConflict, "note was modified concurrently; please retry recovery")
}

func canonicalDurationMs(dataBytes int64) int64 {
	if dataBytes <= 0 {
		return 0
	}
	return dataBytes * 1000 / audio.BytesPerSec
}

func buildRecoverySegments(transcriptID string, res stt.Result, text string, durationMs int64) []*store.TranscriptSegment {
	var out []*store.TranscriptSegment
	for _, s := range res.Segments {
		t := strings.TrimSpace(s.Text)
		if t == "" {
			continue
		}
		out = append(out, &store.TranscriptSegment{
			TranscriptID: transcriptID,
			StartMs:      int64(s.Start * 1000),
			EndMs:        int64(s.End * 1000),
			Text:         t,
			IsFinal:      true,
			Source:       store.SegmentSourceBatch,
		})
	}
	if len(out) == 0 && text != "" {
		out = append(out, &store.TranscriptSegment{
			TranscriptID: transcriptID,
			StartMs:      0,
			EndMs:        durationMs,
			Text:         text,
			IsFinal:      true,
			Source:       store.SegmentSourceBatch,
		})
	}
	return out
}

// appendRecoveredContent appends a dated heading and text paragraphs to a
// TipTap doc JSON without touching existing nodes (existing nodes are kept as
// raw JSON), and appends the same text to the note's plain text. When the
// existing content is empty or not a TipTap doc, a fresh document is built.
func appendRecoveredContent(contentJSON, plainText, heading, text string) (string, string) {
	newNodes := make([]json.RawMessage, 0, 4)
	newNodes = append(newNodes, headingNode(heading))
	newNodes = append(newNodes, paragraphNodes(text)...)

	plain := appendPlainText(plainText, heading, text)

	trimmed := strings.TrimSpace(contentJSON)
	if trimmed != "" && trimmed != "{}" {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &doc); err == nil {
			var typ string
			if raw, ok := doc["type"]; ok && json.Unmarshal(raw, &typ) == nil && typ == "doc" {
				var content []json.RawMessage
				contentOK := true
				if raw, ok := doc["content"]; ok && string(raw) != "null" {
					if err := json.Unmarshal(raw, &content); err != nil {
						contentOK = false
					}
				}
				if contentOK {
					content = append(content, newNodes...)
					if b, err := json.Marshal(content); err == nil {
						doc["content"] = b
						if out, err := json.Marshal(doc); err == nil {
							return string(out), plain
						}
					}
				}
			}
		}
	}

	contentJSONBytes, err := json.Marshal(newNodes)
	if err != nil {
		contentJSONBytes = []byte("[]")
	}
	doc := map[string]json.RawMessage{
		"type":    json.RawMessage(`"doc"`),
		"content": contentJSONBytes,
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return `{"type":"doc","content":[]}`, plain
	}
	return string(out), plain
}

func appendPlainText(existing, heading, text string) string {
	existing = strings.TrimRight(existing, " \t\r\n")
	if existing == "" {
		return heading + "\n\n" + text
	}
	return existing + "\n\n" + heading + "\n\n" + text
}

func headingNode(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":    "heading",
		"attrs":   map[string]any{"level": 2},
		"content": []map[string]any{{"type": "text", "text": text}},
	})
	return b
}

func paragraphNodes(text string) []json.RawMessage {
	var out []json.RawMessage
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, paragraphNode(line))
	}
	if len(out) == 0 {
		out = append(out, paragraphNode(""))
	}
	return out
}

func paragraphNode(text string) json.RawMessage {
	var node map[string]any
	if text == "" {
		node = map[string]any{"type": "paragraph"}
	} else {
		node = map[string]any{
			"type":    "paragraph",
			"content": []map[string]any{{"type": "text", "text": text}},
		}
	}
	b, _ := json.Marshal(node)
	return b
}
