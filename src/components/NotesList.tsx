import { useCallback, useEffect, useRef, useState } from 'react';
import { useNotesStore } from '../stores/notesStore';

/**
 * NotesList displays a searchable, filterable list of notes with
 * pin/archive/trash actions and a context menu for each note.
 */
export function NotesList() {
  const notes = useNotesStore((s) => s.notes);
  const notesLoading = useNotesStore((s) => s.notesLoading);
  const notesError = useNotesStore((s) => s.notesError);
  const loadNotes = useNotesStore((s) => s.loadNotes);
  const filter = useNotesStore((s) => s.filter);
  const searchQuery = useNotesStore((s) => s.searchQuery);
  const softDeleteNote = useNotesStore((s) => s.softDeleteNote);
  const restoreNote = useNotesStore((s) => s.restoreNote);
  const activeNote = useNotesStore((s) => s.activeNote);
  const loadNote = useNotesStore((s) => s.loadNote);

  const [activeFilter, setActiveFilter] = useState<NotesListFilter>(filter);
  const [query, setQuery] = useState(searchQuery);
  const [contextMenu, setContextMenu] = useState<{ id: string; x: number; y: number } | null>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);

  // Derive filtered/sorted notes.
  const filteredNotes = notes.filter((n) => {
    if (activeFilter === 'pinned' && !n.isPinned) return false;
    if (activeFilter === 'archived' && !n.isArchived) return false;
    if (activeFilter === 'trashed' && !n.isTrashed) return false;
    if (activeFilter === 'all' && (n.isArchived || n.isTrashed)) return false;
    if (query && !n.title.toLowerCase().includes(query.toLowerCase()) && !n.plainText.toLowerCase().includes(query.toLowerCase())) {
      return false;
    }
    return true;
  });

  const pinnedCount = notes.filter((n) => n.isPinned && !n.isArchived && !n.isTrashed).length;
  const totalCount = notes.filter((n) => !n.isArchived && !n.isTrashed).length;

  useEffect(() => {
    setActiveFilter(filter);
    setQuery(searchQuery);
    void loadNotes();
  }, [filter, searchQuery, loadNotes]);

  const handleSearch = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      setQuery(e.target.value);
    },
    []
  );

  const handleContextMenu = (e: React.MouseEvent, id: string) => {
    e.preventDefault();
    setContextMenu({ id, x: e.clientX, y: e.clientY });
  };

  const handleDelete = (id: string) => {
    void softDeleteNote(id);
    setContextMenu(null);
  };

  const handleRestore = (id: string) => {
    void restoreNote(id);
    setContextMenu(null);
  };

  const handleContextMenuClose = useCallback(() => {
    setContextMenu(null);
  }, []);

  // Close context menu on click elsewhere.
  useEffect(() => {
    const onClick = () => setContextMenu(null);
    document.addEventListener('mousedown', onClick);
    return () => document.removeEventListener('mousedown', onClick);
  }, []);

  return (
    <div className="notes-list" onContextMenu={handleContextMenuClose}>
      <div className="notes-list-header">
        <input
          ref={searchInputRef}
          type="text"
          className="notes-search"
          value={query}
          onChange={handleSearch}
          placeholder="Search notes…"
          aria-label="Search notes"
          autoComplete="off"
          spellCheck={false}
        />
        <div className="notes-filter-chips">
          <button
            type="button"
            className={`filter-chip ${activeFilter === 'all' ? 'is-active' : ''}`}
            onClick={() => setActiveFilter('all')}
            aria-pressed={activeFilter === 'all'}
          >
            All <span className="chip-count">({totalCount})</span>
          </button>
          <button
            type="button"
            className={`filter-chip ${activeFilter === 'pinned' ? 'is-active' : ''}`}
            onClick={() => setActiveFilter('pinned')}
            aria-pressed={activeFilter === 'pinned'}
          >
            Pinned <span className="chip-count">({pinnedCount})</span>
          </button>
          <button
            type="button"
            className={`filter-chip ${activeFilter === 'archived' ? 'is-active' : ''} ${activeFilter === 'trashed' ? '' : 'hidden'}`}
            onClick={() => setActiveFilter('archived')}
            aria-pressed={activeFilter === 'archived'}
            hidden={activeFilter !== 'trashed'}
          >
            Archived
          </button>
        </div>
        {notesError && <span className="notes-error">{notesError}</span>}
      </div>

      <div className="notes-list-body">
        {notesLoading ? (
          <div className="notes-loading">Loading notes…</div>
        ) : filteredNotes.length === 0 ? (
          <div className="notes-empty">
            {activeFilter === 'trashed'
              ? 'No trashed notes.'
              : activeFilter === 'archived'
                ? 'No archived notes.'
                : activeFilter === 'pinned'
                  ? 'No pinned notes.'
                  : query
                    ? 'No matching notes.'
                    : 'No notes yet. Click "New note" to create one.'}
          </div>
        ) : (
          <ul className="notes-list-items" role="list">
            {filteredNotes.map((note) => {
              const isTrashed = activeFilter === 'trashed';
              return (
                <li key={note.id} className={`notes-list-item ${activeNote?.id === note.id ? 'is-active' : ''}`}>
                  <button
                    type="button"
                    className="notes-list-item-link"
                    onClick={() => void loadNote(note.id)}
                    onContextMenu={(e) => handleContextMenu(e, note.id)}
                    title={note.title || '(no title)'}
                  >
                    <div className="notes-list-item-title">
                      {note.title || '(no title)'}
                      {note.isPinned && <span className="pin-badge" aria-label="Pinned">&#9733;</span>}
                    </div>
                    <div className="notes-list-item-preview">
                      {note.plainText || '(empty)'}
                    </div>
                    <div className="notes-list-item-meta">
                      <span className="updated-at">{formatRelative(note.updatedAt)}</span>
                    </div>
                  </button>
                  <button
                    type="button"
                    className={`notes-list-item-delete ${isTrashed ? 'is-restore' : ''}`}
                    onClick={() => (isTrashed ? handleRestore(note.id) : handleDelete(note.id))}
                    aria-label={isTrashed ? 'Restore note' : 'Delete note'}
                    title={isTrashed ? 'Restore note' : 'Delete note'}
                  >
                    {isTrashed ? '↩' : '×'}
                  </button>
                </li>
              );
            })}
          </ul>
        )}
      </div>

      {contextMenu && (
        <div
          className="notes-context-menu"
          style={{ left: contextMenu.x, top: contextMenu.y }}
          onContextMenu={(e) => e.preventDefault()}
        >
          <button type="button" className="context-menu-item" onClick={() => setContextMenu(null)}>
            Cancel
          </button>
          <button
            type="button"
            className="context-menu-item context-menu-item--danger"
            onClick={() => handleDelete(contextMenu.id)}
          >
            Delete
          </button>
          {activeFilter === 'trashed' && (
            <button type="button" className="context-menu-item" onClick={() => handleRestore(contextMenu.id)}>
              Restore
            </button>
          )}
        </div>
      )}
    </div>
  );
}

function formatRelative(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const now = new Date();
  const diffMs = now.getTime() - d.getTime();
  const diffMins = Math.floor(diffMs / 60000);
  if (diffMins < 1) return 'just now';
  if (diffMins < 60) return `${diffMins}m ago`;
  const diffHours = Math.floor(diffMins / 60);
  if (diffHours < 24) return `${diffHours}h ago`;
  const diffDays = Math.floor(diffHours / 24);
  if (diffDays < 7) return `${diffDays}d ago`;
  return d.toLocaleDateString();
}

type NotesListFilter = 'all' | 'pinned' | 'archived' | 'trashed';

export default NotesList;
