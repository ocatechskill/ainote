import { useCallback, useEffect, useRef, useState } from 'react';
import { useNotesStore } from '../stores/notesStore';
import { NoteEditor } from '../lib/editor/NoteEditor';
import { useAutoSave } from '../lib/editor/useAutoSave';
import { AIActionBar } from './AIActionBar';
import { TTSPlayer } from './TTSPlayer';
import type { DictationState, DictationFinalEvent, DictationErrorEvent } from '../types';
import { bridge } from '../lib/core-bridge';


/**
 * NoteEditorPage is the main note editing surface:
 * - Title input (h1 heading in the editor)
 * - TipTap editor with dictation support
 * - Autosave (600ms debounce + immediate flush on blur/hide/switch)
 * - Empty-note handling
 */
export function NoteEditorPage() {
  const activeNote = useNotesStore((s) => s.activeNote);
  const createNote = useNotesStore((s) => s.createNote);
  const loadNote = useNotesStore((s) => s.loadNote);
  const activeNoteError = useNotesStore((s) => s.activeNoteError);
  const activeNoteLoading = useNotesStore((s) => s.activeNoteLoading);

  const [titleInput, setTitleInput] = useState('');
  const [contentJson, setContentJson] = useState<unknown>({ type: 'doc', content: [] });
  const [plainText, setPlainText] = useState('');
  const [dictationSessionId, setDictationSessionId] = useState<string | null>(null);
  const [partialText, setPartialText] = useState('');
  const [saveError, setSaveError] = useState<string | null>(null);
  const [dictationState, setDictationState] = useState<DictationState | null>(null);
  const ttsRef = useRef<{ pause: () => void; stop: () => void } | null>(null);
  const mountedRef = useRef(false);
  const editorRef = useRef<any>(null);

  // ------------------------------------------------------------------
  // Ensure we have an active note
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!activeNote && !activeNoteLoading && !mountedRef.current) {
      mountedRef.current = true;
      // Try to open the most recent note, or create one.
      void (async () => {
        // Try loading from store (persisted filter/search). For now just create.
        const id = await createNote('Untitled');
        void loadNote(id);
      })();
    }
    mountedRef.current = true;
  }, [activeNote, activeNoteLoading, createNote, loadNote]);

  // ------------------------------------------------------------------
  // Sync active note into local state
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!activeNote) {
      setTitleInput('');
      setContentJson({ type: 'doc', content: [] });
      setPlainText('');
      setDictationSessionId(null);
      setPartialText('');
      setSaveError(null);
      return;
    }

    setTitleInput(activeNote.title);
    setContentJson(activeNote.contentJson ?? { type: 'doc', content: [] });
    setPlainText(activeNote.plainText);
    setDictationSessionId(activeNote.dictationSessionId ?? null);
    setPartialText('');
    setDictationState(null);
  }, [activeNote]);

  // ------------------------------------------------------------------
  // Autosave
  // ------------------------------------------------------------------

  useAutoSave({
    contentJson,
    plainText,
    title: titleInput,
    baseRev: activeNote?.baseRev ?? 0,
    isPinned: activeNote?.isPinned ?? false,
    isArchived: activeNote?.isArchived ?? false,
    isTrashed: activeNote?.isTrashed ?? false,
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

  const onContentChange = useCallback(
    (json: unknown, text: string) => {
      setContentJson(json);
      setPlainText(text);
    },
    []
  );

  const onTitleChange = useCallback((next: string) => {
    setTitleInput(next);
  }, []);

  if (activeNoteLoading) {
    return <div className="note-loading">Loading note…</div>;
  }
  if (!activeNote) {
    return <div className="note-empty">No note open.</div>;
  }

  return (
    <div className="note-editor-page">
      <div className="note-editor-page-header">
        <input
          type="text"
          className="note-title-input"
          value={titleInput}
          onChange={(e) => onTitleChange(e.target.value)}
          placeholder="Untitled note"
          spellCheck={false}
          autoComplete="off"
        />
        {saveError && (
          <span className="note-save-error">Save error: {saveError}</span>
        )}

        {dictationState && dictationState !== 'idle' && (
          <div className={`note-dictation-bar ${dictationState}`} role="status" aria-live="polite">
            <span className="note-dictation-state">{dictationState}</span>
            {dictationState === 'listening' && (
              <span className="note-dictation-provider">{`${dictationState === 'listening' ? 'Listening' : ''}`}</span>
            )}
            {partialText && <span className="note-dictation-partial">{partialText}</span>}
          </div>
        )}
      </div>

      <AIActionBar
        text={plainText}
        onResult={(result) => {
          setPlainText(result);
          setContentJson({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: result }] }] });
        }}
        disabled={!!activeNoteError || !activeNote}
      />

      <TTSPlayer
        text={plainText}
        ref={ttsRef}
        disabled={!!activeNoteError || !activeNote || plainText.trim() === ''}
        autoPlay={false}
      />

      <NoteEditor
        contentJson={contentJson}
        plainText={plainText}
        title={titleInput}
        dictationSessionId={dictationSessionId}
        partialText={partialText}
        onContentChange={onContentChange}
        onEditorReady={setEditorRef}
        disabled={!!activeNoteError}
      />
    </div>
  );
}

export default NoteEditorPage;
