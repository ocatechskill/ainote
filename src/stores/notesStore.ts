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
  updateNote: (patch: Partial<NoteState> & { id: string }) => Promise<NoteState>;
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
        // Saves any note by id (not only the active one) so an editor being
        // unmounted on a note switch can still flush its pending changes.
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
          const state = get();
          const current = state.activeNote?.id === id ? state.activeNote : null;
          const listItem = state.notes.find((n) => n.id === id);
          if (!current && !listItem) {
            throw new Error(`Note ${id} not found`);
          }
          const resolvedContent = contentJson ?? current?.contentJson;
          if (resolvedContent === undefined) {
            throw new Error('contentJson is required when saving a non-active note');
          }
          const payload = {
            id,
            title: title ?? current?.title ?? listItem?.title ?? '',
            contentJson: resolvedContent,
            plainText: plainText ?? current?.plainText ?? '',
            baseRev: baseRev ?? current?.baseRev ?? listItem?.baseRev ?? 0,
            isPinned: isPinned ?? current?.isPinned ?? listItem?.isPinned ?? false,
            isArchived: isArchived ?? current?.isArchived ?? listItem?.isArchived ?? false,
            isTrashed: isTrashed ?? current?.isTrashed ?? listItem?.isTrashed ?? false,
            ...(dictationSessionId !== undefined ? { dictationSessionId } : {}),
          };

          // Optimistic update.
          const prevActive = state.activeNote;
          set((s) => ({
            activeNoteError: null,
            notes: s.notes.map((n) =>
              n.id === id
                ? {
                    ...n,
                    title: payload.title,
                    plainText: payload.plainText,
                    isPinned: payload.isPinned,
                    isArchived: payload.isArchived,
                    isTrashed: payload.isTrashed,
                  }
                : n
            ),
            activeNote:
              s.activeNote?.id === id
                ? {
                    ...s.activeNote,
                    title: payload.title,
                    contentJson: payload.contentJson,
                    plainText: payload.plainText,
                    isPinned: payload.isPinned,
                    isArchived: payload.isArchived,
                    isTrashed: payload.isTrashed,
                  }
                : s.activeNote,
          }));

          try {
            const res = await request<{ note: NoteState }>(
              'notes.update',
              {
                id,
                title: payload.title,
                contentJson: payload.contentJson,
                plainText: payload.plainText,
                baseRev: payload.baseRev,
                isPinned: payload.isPinned,
                isArchived: payload.isArchived,
                isTrashed: payload.isTrashed,
                ...(dictationSessionId !== undefined ? { dictationSessionId } : {}),
              },
              { timeoutMs: 10_000 }
            );
            const saved: NoteState = {
              ...res.note,
              contentJson: res.note?.contentJson ?? payload.contentJson,
              isPinned: toBool(res.note?.isPinned),
              isArchived: toBool(res.note?.isArchived),
              isTrashed: toBool(res.note?.isTrashed),
            };
            set((s) => ({
              activeNote:
                s.activeNote?.id === id
                  ? {
                      ...s.activeNote,
                      ...saved,
                      contentJson: saved.contentJson,
                    }
                  : s.activeNote,
              notes: s.notes.map((n) =>
                n.id === id
                  ? {
                      ...n,
                      title: saved.title,
                      plainText: saved.plainText,
                      baseRev: saved.baseRev,
                      isPinned: saved.isPinned,
                      isArchived: saved.isArchived,
                      isTrashed: saved.isTrashed,
                    }
                  : n
              ),
            }));
            return saved;
          } catch (err) {
            const ce = err as CoreError;
            // Revert optimistic update on conflict or error.
            set((s) => ({
              activeNote: s.activeNote?.id === id ? prevActive : s.activeNote,
              activeNoteError: ce?.message ?? 'Update failed',
            }));
            throw new Error(ce?.message ?? 'Update failed');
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
