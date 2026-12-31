import { useCallback, useEffect, useRef, useState } from 'react';
import { useNotesStore, type NoteState } from '../stores/notesStore';
import { NoteEditor } from '../lib/editor/NoteEditor';
import { normalizeNoteContent } from '../lib/editor/content';
import { useAutoSave } from '../lib/editor/useAutoSave';
import { AIActionBar } from './AIActionBar';
import { TTSPlayer } from './TTSPlayer';
import type { DictationState, DictationFinalEvent, DictationErrorEvent } from '../types';
import { bridge } from '../lib/core-bridge';

/**
 * NoteEditorPage is the main note editing surface:
 * - Loads the active note (or the most recent note on first launch)
 * - Renders a per-note editor pane keyed by note id so autosave state never
 *   bleeds across note switches
 * - Title input, TipTap editor with dictation support, and a collapsible
 *   bottom dock for AI actions and read-aloud
 */
export function NoteEditorPage() {
  const activeNote = useNotesStore((s) => s.activeNote);
  const activeNoteLoading = useNotesStore((s) => s.activeNoteLoading);
  const notesLoading = useNotesStore((s) => s.notesLoading);

  // On mount, open the most recent note or create one if the collection is empty.
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      const store = useNotesStore.getState();
      if (store.activeNote) return;
      await store.loadNotes().catch(() => {});
      if (cancelled) return;
      const state = useNotesStore.getState();
      if (state.activeNote) return;
      if (state.notes.length > 0) {
        await state.loadNote(state.notes[0].id);
      } else {
        await state.createNote('Untitled').catch(() => {});
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  if (!activeNote) {
    if (activeNoteLoading || notesLoading) {
      return <div className="note-loading">Loading notes…</div>;
    }
    return (
      <div className="note-empty">
        No note open. Click “+ New note” to start writing.
      </div>
    );
  }

  return <NotePane key={activeNote.id} note={activeNote} />;
}

function NotePane({ note }: { note: NoteState }) {
  const activeNoteError = useNotesStore((s) => s.activeNoteError);

  const [titleInput, setTitleInput] = useState(note.title);
  const [contentJson, setContentJson] = useState<unknown>(() => normalizeNoteContent(note.contentJson));
  const [plainText, setPlainText] = useState(note.plainText ?? '');
  const dictationSessionId = note.dictationSessionId ?? null;
  const partialText = '';
  const [saveError, setSaveError] = useState<string | null>(null);
  const [dictationState, setDictationState] = useState<DictationState | null>(null);
  const [panel, setPanel] = useState<'ai' | 'tts' | null>(null);
  const ttsRef = useRef<{ pause: () => void; stop: () => void } | null>(null);
  const editorRef = useRef<any>(null);

  // ------------------------------------------------------------------
  // Autosave
  // ------------------------------------------------------------------

  useAutoSave({
    noteId: note.id,
    contentJson,
    plainText,
    title: titleInput,
    baseRev: note.baseRev,
    isPinned: note.isPinned,
    isArchived: note.isArchived,
    isTrashed: note.isTrashed,
    dictationSessionId,
    onSaved: () => setSaveError(null),
    onSaveError: (msg) => setSaveError(msg),
  });

  // ------------------------------------------------------------------
  // Dictation events (from Go core via CoreBridge)
  // ------------------------------------------------------------------

  useEffect(() => {
    const offFinal = bridge.on('dictation.final', (evt) => {
      const payload = evt.payload as DictationFinalEvent;

      // Insert committed chunk text into the editor at the anchor paragraph.
      const editor = editorRef.current;
      if (editor && payload.text && dictationSessionId) {
        editor.chain().focus().command(({ commands }: { commands: any }) => {
          return commands.dictationSession?.insertDictationText(dictationSessionId, payload.text);
        }).run();
      }
    });

    const offState = bridge.on('dictation.state', (evt) => {
      const payload = evt.payload as { state: string };
      const state = payload.state as DictationState;
      setDictationState(state);
      // Pause TTS when dictation starts listening/stopping/finalizing.
      if (state === 'listening' || state === 'stopping' || state === 'finalizing') {
        ttsRef.current?.pause();
      }
    });

    const offError = bridge.on('dictation.error', (evt) => {
      const payload = evt.payload as DictationErrorEvent;
      if (payload.error) {
        setSaveError(`Dictation: ${payload.error}`);
      }
    });

    return () => {
      offFinal();
      offState();
      offError();
    };
  }, [dictationSessionId]);

  // Expose the editor instance so dictation text can be inserted.
  const setEditorRef = useCallback((editor: any) => {
    editorRef.current = editor;
  }, []);

  // ------------------------------------------------------------------
  // Handlers
  // ------------------------------------------------------------------

  const onContentChange = useCallback((json: unknown, text: string) => {
    setContentJson(json);
    setPlainText(text);
  }, []);

  const onTitleChange = useCallback((next: string) => {
    setTitleInput(next);
  }, []);

  const focusEditor = useCallback(() => {
    const el = document.querySelector<HTMLElement>('.note-editor-content .ProseMirror');
    el?.focus();
  }, []);

  const wordCount = plainText.trim() ? plainText.trim().split(/\s+/).length : 0;
  const errorMessage = saveError ?? activeNoteError;

  return (
    <div className="note-editor-page">
      <div className="note-editor-scroll">
        <div className="note-editor-page-header">
          <input
            type="text"
            className="note-title-input"
            value={titleInput}
            onChange={(e) => onTitleChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                focusEditor();
              }
            }}
            placeholder="Untitled note"
            spellCheck={false}
            autoComplete="off"
          />
          {errorMessage && (
            <span className="note-save-error">Save error: {errorMessage}</span>
          )}

          {dictationState && dictationState !== 'idle' && (
            <div className={`note-dictation-bar ${dictationState}`} role="status" aria-live="polite">
              <span className="note-dictation-state">{dictationState}</span>
              {dictationState === 'listening' && (
                <span className="note-dictation-provider">Listening</span>
              )}
              {partialText && <span className="note-dictation-partial">{partialText}</span>}
            </div>
          )}
        </div>

        <NoteEditor
          contentJson={contentJson}
          plainText={plainText}
          title={titleInput}
          dictationSessionId={dictationSessionId}
          partialText={partialText}
          onContentChange={onContentChange}
          onEditorReady={setEditorRef}
          disabled={false}
        />
      </div>

      <div className={`note-editor-dock ${panel ? 'is-open' : ''}`}>
        <div className={`note-editor-panel ${panel === 'ai' ? 'is-active' : ''}`}>
          <AIActionBar
            text={plainText}
            onResult={(result) => {
              setPlainText(result);
              setContentJson({
                type: 'doc',
                content: result
                  ? [{ type: 'paragraph', content: [{ type: 'text', text: result }] }]
                  : [],
              });
            }}
            disabled={!note}
          />
        </div>
        <div className={`note-editor-panel ${panel === 'tts' ? 'is-active' : ''}`}>
          <TTSPlayer
            text={plainText}
            ref={ttsRef}
            disabled={!note || plainText.trim() === ''}
            autoPlay={false}
          />
        </div>
      </div>

      <div className="note-editor-toolbar">
        <button
          type="button"
          className={`editor-tool-btn ${panel === 'ai' ? 'is-active' : ''}`}
          onClick={() => setPanel((p) => (p === 'ai' ? null : 'ai'))}
          title="AI writing tools"
          aria-expanded={panel === 'ai'}
        >
          ✨ AI actions
        </button>
        <button
          type="button"
          className={`editor-tool-btn ${panel === 'tts' ? 'is-active' : ''}`}
          onClick={() => setPanel((p) => (p === 'tts' ? null : 'tts'))}
          title="Read note aloud"
          aria-expanded={panel === 'tts'}
        >
          🔊 Read aloud
        </button>
        <span className="editor-toolbar-spacer" />
        <span className="editor-word-count">
          {wordCount} {wordCount === 1 ? 'word' : 'words'}
        </span>
      </div>
    </div>
  );
}

export default NoteEditorPage;
