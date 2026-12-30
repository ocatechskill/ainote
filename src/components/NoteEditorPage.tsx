import { useCallback, useEffect, useRef, useState } from 'react';
import { useNotesStore } from '../stores/notesStore';
import { NoteEditor } from '../lib/editor/NoteEditor';
import { useAutoSave } from '../lib/editor/useAutoSave';
import { AIActionBar } from './AIActionBar';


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
  const mountedRef = useRef(false);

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
      </div>

      <AIActionBar
        text={plainText}
        onResult={(result) => {
          setPlainText(result);
          setContentJson({ type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: result }] }] });
        }}
        disabled={!!activeNoteError || !activeNote}
      />

      <NoteEditor
        contentJson={contentJson}
        plainText={plainText}
        title={titleInput}
        dictationSessionId={dictationSessionId}
        partialText={partialText}
        onContentChange={onContentChange}
        disabled={!!activeNoteError}
      />
    </div>
  );
}

export default NoteEditorPage;
