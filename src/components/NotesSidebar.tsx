import { useCallback } from 'react';
import { useNotesStore } from '../stores/notesStore';
import type { WindowMode } from '../modes';

export interface NotesSidebarProps {
  mode: WindowMode;
  onModeChange: (next: WindowMode) => void;
  onNewNote: () => void;
  onExport: () => void;
}

/**
 * NotesSidebar shows filters, note count, and quick actions (new note, export).
 */
export function NotesSidebar({ mode, onModeChange, onNewNote, onExport }: NotesSidebarProps) {
  const filter = useNotesStore((s) => s.filter);
  const setFilter = useNotesStore((s) => s.setFilter);
  const pinnedCount = useNotesStore((s) => s.notes.filter((n) => n.isPinned && !n.isArchived && !n.isTrashed).length);
  const totalCount = useNotesStore((s) => s.notes.filter((n) => !n.isArchived && !n.isTrashed).length);
  const notesLoading = useNotesStore((s) => s.notesLoading);

  const handleModeChange = useCallback(
    (next: WindowMode) => {
      onModeChange(next);
    },
    [onModeChange]
  );

  return (
    <aside className="notes-sidebar">
      <div className="sidebar-header">
        <button
          type="button"
          className="sidebar-btn"
          onClick={onNewNote}
          title="New note"
          aria-label="New note"
        >
          + New note
        </button>
        <button
          type="button"
          className="sidebar-btn sidebar-btn--export"
          onClick={onExport}
          title="Export note"
          aria-label="Export note"
          disabled={notesLoading}
        >
          Export
        </button>
      </div>

      <div className="sidebar-filters">
        <button
          type="button"
          className={`filter-chip ${filter === 'all' ? 'is-active' : ''}`}
          onClick={() => setFilter('all')}
          aria-pressed={filter === 'all'}
        >
          All <span className="chip-count">({totalCount})</span>
        </button>
        <button
          type="button"
          className={`filter-chip ${filter === 'pinned' ? 'is-active' : ''}`}
          onClick={() => setFilter('pinned')}
          aria-pressed={filter === 'pinned'}
        >
          Pinned <span className="chip-count">({pinnedCount})</span>
        </button>
        <button
          type="button"
          className={`filter-chip ${filter === 'archived' ? 'is-active' : ''}`}
          onClick={() => setFilter('archived')}
          aria-pressed={filter === 'archived'}
        >
          Archived
        </button>
        <button
          type="button"
          className={`filter-chip ${filter === 'trashed' ? 'is-active' : ''}`}
          onClick={() => setFilter('trashed')}
          aria-pressed={filter === 'trashed'}
        >
          Trash
        </button>
      </div>

      <div className="sidebar-modes">
        <label className="mode-label">View mode</label>
        <div className="mode-group" role="radiogroup" aria-label="Window mode">
          {(['pill', 'note', 'studio'] as WindowMode[]).map((m) => (
            <button
              key={m}
              type="button"
              className={`mode-btn ${mode === m ? 'is-active' : ''}`}
              role="radio"
              aria-pressed={mode === m}
              onClick={() => handleModeChange(m)}
              title={m.charAt(0).toUpperCase() + m.slice(1)}
            >
              {m === 'pill' ? 'Pill' : m === 'note' ? 'Floating note' : 'Studio'}
            </button>
          ))}
        </div>
      </div>
    </aside>
  );
}

export default NotesSidebar;
