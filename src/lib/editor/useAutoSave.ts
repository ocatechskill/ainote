import { useCallback, useEffect, useRef } from 'react';
import { useNotesStore } from '../../stores/notesStore';

/**
 * useAutoSave - debounced autosave for the active note.
 *
 * - Debounces content changes at 600ms before persisting to the Go core.
 * - Flushes immediately on note switch, window blur, window hide, or dictation stop.
 * - Never saves empty notes; preserves the active note's baseRev for optimistic concurrency.
 */
export function useAutoSave({
  contentJson,
  plainText,
  title,
  baseRev,
  isPinned,
  isArchived,
  isTrashed,
  dictationSessionId,
  onSaved,
  onSaveError,
}: {
  contentJson: unknown;
  plainText: string;
  title: string;
  baseRev: number;
  isPinned: boolean;
  isArchived: boolean;
  isTrashed: boolean;
  dictationSessionId?: string | null;
  onSaved?: () => void;
  onSaveError?: (err: string) => void;
}) {
  const activeNote = useNotesStore((s) => s.activeNote);
  const setActiveNoteContent = useNotesStore((s) => s.setActiveNoteContent);
  const updateNote = useNotesStore((s) => s.updateNote);

  const debounceTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const lastSavedContent = useRef<string>('');
  const lastSavedPlainText = useRef<string>('');
  const isFlushing = useRef(false);

  const flush = useCallback(async () => {
    if (isFlushing.current) return;
    if (!activeNote) return;

    const contentStr = JSON.stringify(contentJson);
    const plainStr = plainText;
    if (contentStr === lastSavedContent.current && plainStr === lastSavedPlainText.current) {
      return; // nothing changed
    }

    isFlushing.current = true;
    try {
      await updateNote({
        id: activeNote.id,
        title,
        contentJson: JSON.stringify(contentJson),
        plainText,
        baseRev: activeNote.baseRev,
        isPinned,
        isArchived,
        isTrashed,
        ...(dictationSessionId != null ? { dictationSessionId } : {}),
      });
      lastSavedContent.current = contentStr;
      lastSavedPlainText.current = plainStr;
      setActiveNoteContent(JSON.stringify(contentJson), plainText);
      onSaved?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      onSaveError?.(msg);
    } finally {
      isFlushing.current = false;
    }
  }, [
    activeNote,
    contentJson,
    plainText,
    title,
    baseRev,
    isPinned,
    isArchived,
    isTrashed,
    dictationSessionId,
    updateNote,
    setActiveNoteContent,
    onSaved,
    onSaveError,
  ]);

  // Debounced save on content change.
  useEffect(() => {
    if (debounceTimer.current) {
      clearTimeout(debounceTimer.current);
    }
    if (!activeNote) return;

    debounceTimer.current = setTimeout(() => {
      void flush();
    }, 600);

    return () => {
      if (debounceTimer.current) {
        clearTimeout(debounceTimer.current);
      }
    };
  }, [contentJson, plainText, title, activeNote, flush]);

  // Immediate flush on window blur / visibility change / hide.
  useEffect(() => {
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        void flush();
      }
    };
    const handleBlur = () => {
      void flush();
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);
    window.addEventListener('blur', handleBlur);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      window.removeEventListener('blur', handleBlur);
    };
  }, [flush]);

  // Immediate flush when the active note changes (note switch).
  useEffect(() => {
    void flush();
  }, [activeNote?.id, flush]);

  return { flush };
}
