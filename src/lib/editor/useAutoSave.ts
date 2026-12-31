import { useCallback, useEffect, useRef } from 'react';
import { useNotesStore } from '../../stores/notesStore';

export interface UseAutoSaveOptions {
  /** Id of the note this editor instance owns. */
  noteId: string;
  /** Parsed TipTap JSON document (never a stringified document). */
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
}

function serializeContent(value: unknown): string {
  try {
    return JSON.stringify(value);
  } catch {
    return '{}';
  }
}

function snapshotKey(content: string, plainText: string, title: string): string {
  return `${title}\u0000${plainText}\u0000${content}`;
}

/**
 * useAutoSave - debounced autosave for one open note.
 *
 * - Debounces content changes at 600ms before persisting to the Go core.
 * - Flushes immediately on window blur, window hide, or when the editor pane
 *   unmounts (note switch / view change). Saves target the owning note id so
 *   pending edits are never written into a different note.
 * - Content is serialized exactly once here; the stored JSON is a TipTap doc.
 */
export function useAutoSave(options: UseAutoSaveOptions) {
  const updateNote = useNotesStore((s) => s.updateNote);

  // Always flush the latest values without re-creating timers/callbacks.
  const latest = useRef(options);
  latest.current = options;

  const savedKeyRef = useRef<string | null>(null);
  if (savedKeyRef.current === null) {
    savedKeyRef.current = snapshotKey(
      serializeContent(options.contentJson),
      options.plainText,
      options.title,
    );
  }

  const isFlushing = useRef(false);
  const pendingSaveRef = useRef(false);

  const flush = useCallback(async () => {
    const current = latest.current;
    const contentStr = serializeContent(current.contentJson);
    const key = snapshotKey(contentStr, current.plainText, current.title);
    if (key === savedKeyRef.current) return;

    if (isFlushing.current) {
      // Another save is in flight; run again after it finishes.
      pendingSaveRef.current = true;
      return;
    }

    isFlushing.current = true;
    try {
      const saved = await updateNote({
        id: current.noteId,
        title: current.title,
        contentJson: contentStr,
        plainText: current.plainText,
        baseRev: current.baseRev,
        isPinned: current.isPinned,
        isArchived: current.isArchived,
        isTrashed: current.isTrashed,
        ...(current.dictationSessionId != null ? { dictationSessionId: current.dictationSessionId } : {}),
      });
      savedKeyRef.current = key;
      if (saved && typeof saved.baseRev === 'number') {
        latest.current = { ...latest.current, baseRev: saved.baseRev };
      }
      current.onSaved?.();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      // Keep savedKeyRef unchanged so the next debounce retries the save.
      current.onSaveError?.(msg);
    } finally {
      isFlushing.current = false;
      if (pendingSaveRef.current) {
        pendingSaveRef.current = false;
        void flush();
      }
    }
  }, [updateNote]);

  // Debounced save whenever editable state changes.
  const { contentJson, plainText, title } = options;
  useEffect(() => {
    const timer = setTimeout(() => {
      void flush();
    }, 600);
    return () => {
      clearTimeout(timer);
    };
  }, [contentJson, plainText, title, flush]);

  // Flush on window blur / visibility change (hide to tray, app switch).
  useEffect(() => {
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden') void flush();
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

  // Flush pending changes when this note's editor unmounts.
  useEffect(() => {
    return () => {
      void flush();
    };
  }, [flush]);

  return { flush };
}
