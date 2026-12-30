import { create } from 'zustand';
import { persist, devtools } from 'zustand/middleware';
import { request, type CoreError } from '../lib/core-bridge';
import type { NoteListItem } from '../types';

/**
 * Notes store (Zustand).
 *
 * Holds the active note list and the currently open note. All writes go
 * through the Go core via CoreBridge; the store mirrors results optimistically
 * where safe and reconciles on error.
 */

const EMPTY_DOC = { type: 'doc', content: [] as Array<{ type: string; content: unknown[] }> };

export interface NoteState {
  id: string;
  title: string;
  contentJson: string;
  plainText: string;
  baseRev: number;
  isPinned: boolean;
  isArchived: boolean;
  isTrashed: boolean;
  dictationSessionId?: string;
  createdAt: string;
  updatedAt: string;
}

interface NotesStore {
  // ---- List ----
  notes: NoteListItem[];
  notesLoading: boolean;
  notesError: string | null;
  filter: 'all' | 'pinned' | 'archived' | 'trashed';
  searchQuery: string;

  // ---- Active note ----
  activeNote: NoteState | null;
  activeNoteLoading: boolean;
  activeNoteError: string | null;

  // ---- Actions ----
  loadNotes: () => Promise<void>;
  setFilter: (filter: NotesStore['filter']) => void;
  setSearchQuery: (query: string) => void;
  createNote: (title?: string, contentJson?: string) => Promise<string>;
  loadNote: (id: string) => Promise<void>;
  updateNote: (patch: Partial<NoteState> & { id: string }) => Promise<void>;
  softDeleteNote: (id: string) => Promise<void>;
  restoreNote: (id: string) => Promise<void>;
  clearActiveNote: () => void;
  setActiveNoteContent: (contentJson: string, plainText: string) => void;
}

const toBool = (v: unknown): boolean => v === true || v === 1;

export const useNotesStore = create<NotesStore>()(
  devtools(
    persist(
      (set, get) => ({
        // ---- Initial state ----
        notes: [],
        notesLoading: false,
        notesError: null,
        filter: 'all',
        searchQuery: '',
        activeNote: null,
        activeNoteLoading: false,
        activeNoteError: null,

        // ---- List ----
        loadNotes: async () => {
          set({ notesLoading: true, notesError: null });
          try {
            const res = await request<{ notes: NoteListItem[] }>(
              'notes.list',
              {
                archived: false,
                trashed: false,
                limit: 100,
                sort: 'updated',
                sortDesc: true,
              },
              { timeoutMs: 10_000 }
            );
            const notes = (res.notes ?? []).map((n) => ({
              ...n,
              isPinned: toBool(n.isPinned),
              isArchived: toBool(n.isArchived),
              isTrashed: toBool(n.isTrashed),
            }));
            set({ notes, notesLoading: false, notesError: null });
          } catch (err) {
            const ce = err as CoreError;
            set({
              notesError: ce?.message ?? 'Failed to load notes',
              notesLoading: false,
            });
          }
        },

        setFilter: (filter) => set({ filter }),
        setSearchQuery: (query) => set({ searchQuery: query }),

        // ---- Create ----
        createNote: async (title = 'Untitled', contentJson) => {
          set({ activeNoteError: null });
          const doc = contentJson ?? JSON.stringify(EMPTY_DOC);
          const plainText = '';
          const res = await request<{ note: NoteState }>(
            'notes.create',
            { title, contentJson: doc, plainText },
            { timeoutMs: 10_000 }
          );
          const note = res.note;
          const item: NoteListItem = {
            id: note.id,
            title: note.title,
            plainText: note.plainText,
            baseRev: note.baseRev,
            isPinned: toBool(note.isPinned),
            isArchived: toBool(note.isArchived),
            isTrashed: toBool(note.isTrashed),
            createdAt: note.createdAt,
            updatedAt: note.updatedAt,
            ...(note.dictationSessionId ? { dictationSessionId: note.dictationSessionId } : {}),
          };
          set((state) => ({
            notes: [item, ...state.notes],
            activeNote: { ...note, contentJson: doc },
            activeNoteLoading: false,
            activeNoteError: null,
          }));
          return note.id;
        },

        // ---- Load single ----
        loadNote: async (id) => {
          set({ activeNoteLoading: true, activeNoteError: null });
          try {
            const res = await request<{ note: NoteState }>('notes.get', { id }, { timeoutMs: 10_000 });
            const note = res.note;
            set({
              activeNote: {
                ...note,
                contentJson: note.contentJson,
              },
              activeNoteLoading: false,
              activeNoteError: null,
            });
          } catch (err) {
            const ce = err as CoreError;
            set({
              activeNoteError: ce?.message ?? 'Failed to load note',
              activeNoteLoading: false,
            });
          }
        },

        // ---- Update ----
        updateNote: async (patch) => {
          const {
            id,
            contentJson,
            plainText,
            title,
            baseRev,
            isPinned,
            isArchived,
            isTrashed,
            dictationSessionId,
          } = patch;
          const current = get().activeNote;
          if (!current || current.id !== id) return;

          // Optimistic update.
          const prev = get().activeNote;
          set((state) => ({
            notes: state.notes.map((n) =>
              n.id === id
                ? {
                    ...n,
                    ...(title !== undefined ? { title } : {}),
                    ...(plainText !== undefined ? { plainText } : {}),
                    ...(isPinned !== undefined ? { isPinned } : {}),
                    ...(isArchived !== undefined ? { isArchived } : {}),
                    ...(isTrashed !== undefined ? { isTrashed } : {}),
                  }
                : n
            ),
            activeNote:
              state.activeNote?.id === id
                ? {
                    ...state.activeNote,
                    ...(title !== undefined ? { title } : {}),
                    ...(contentJson !== undefined ? { contentJson } : {}),
                    ...(plainText !== undefined ? { plainText } : {}),
                    ...(isPinned !== undefined ? { isPinned } : {}),
                    ...(isArchived !== undefined ? { isArchived } : {}),
                    ...(isTrashed !== undefined ? { isTrashed } : {}),
                  }
                : state.activeNote,
          }));

          try {
            await request(
              'notes.update',
              {
                id,
                title: title ?? current.title,
                contentJson: contentJson ?? current.contentJson,
                plainText: plainText ?? current.plainText,
                baseRev: baseRev ?? current.baseRev,
                isPinned: isPinned ?? current.isPinned,
                isArchived: isArchived ?? current.isArchived,
                isTrashed: isTrashed ?? current.isTrashed,
                ...(dictationSessionId !== undefined ? { dictationSessionId } : {}),
              },
              { timeoutMs: 10_000 }
            );
            // Refresh the note to get the new baseRev.
            const res = await request<{ note: NoteState }>('notes.get', { id }, { timeoutMs: 10_000 });
            const note = res.note;
            set((state) => ({
              activeNote:
                state.activeNote?.id === id
                  ? { ...note, contentJson: contentJson ?? current.contentJson }
                  : state.activeNote,
              notes: state.notes.map((n) =>
                n.id === id
                  ? { ...n, title: note.title, plainText: note.plainText, baseRev: note.baseRev }
                  : n
              ),
            }));
          } catch (err) {
            const ce = err as CoreError;
            // Revert optimistic update on conflict or error.
            set({ activeNote: prev, activeNoteError: ce?.message ?? 'Update failed' });
          }
        },

        // ---- Soft delete ----
        softDeleteNote: async (id) => {
          set((state) => ({
            notes: state.notes.map((n) =>
              n.id === id ? { ...n, isTrashed: true } : n
            ),
            activeNote: state.activeNote?.id === id ? null : state.activeNote,
          }));
          try {
            await request('notes.delete', { id }, { timeoutMs: 10_000 });
          } catch (err) {
            const ce = err as CoreError;
            set({ activeNoteError: ce?.message ?? 'Delete failed' });
          }
        },

        // ---- Restore ----
        restoreNote: async (id) => {
          try {
            await request('notes.restore', { id }, { timeoutMs: 10_000 });
            await get().loadNotes();
          } catch (err) {
            const ce = err as CoreError;
            set({ activeNoteError: ce?.message ?? 'Restore failed' });
          }
        },

        // ---- Clear active ----
        clearActiveNote: () => set({ activeNote: null }),

        // ---- Local content update (for editor + autosave) ----
        setActiveNoteContent: (contentJson, plainText) => {
          const current = get().activeNote;
          if (!current) return;
          set((state) => ({
            activeNote:
              state.activeNote?.id === current.id
                ? { ...state.activeNote, contentJson, plainText, updatedAt: new Date().toISOString() }
                : state.activeNote,
          }));
        },
      }),
      {
        name: 'ainote-notes',
        partialize: (state) => ({
          filter: state.filter,
          searchQuery: state.searchQuery,
        }),
      }
    )
  )
);
