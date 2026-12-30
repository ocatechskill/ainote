import { useCallback, useState } from 'react';
import { os } from '@neutralinojs/lib';
import { request, type CoreError } from '../lib/core-bridge';

export interface ExportDialogProps {
  noteId: string | null;
  noteTitle: string;
  open: boolean;
  onClose: () => void;
  onExported: () => void;
}

/**
 * ExportDialog lets the user export a note to Markdown, TXT, or JSON.
 * It uses os.showSaveDialog to pick the destination, then calls notes.export.
 */
export function ExportDialog({ noteId, noteTitle, open, onClose, onExported }: ExportDialogProps) {
  const [format, setFormat] = useState<'markdown' | 'txt' | 'json'>('markdown');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleClose = useCallback(() => {
    setError(null);
    setSaving(false);
    onClose();
  }, [onClose]);

  const handleExport = useCallback(async () => {
    if (!noteId) return;
    setSaving(true);
    setError(null);
    try {
      // 1. Ask user for destination file (Neutino passes a default filename string).
      const filePath = await os.showSaveDialog(`${noteTitle.replace(/[^a-z0-9]/gi, '_') || 'note'}.${format === 'markdown' ? 'md' : format}`);
      if (!filePath) {
        setSaving(false);
        return; // user cancelled
      }

      // 2. Call notes.export on the Go core.
      await request<{ path: string; bytes: number }>(
        'notes.export',
        { id: noteId, format, path: filePath },
        { timeoutMs: 15_000 }
      );
      setSaving(false);
      onExported();
      handleClose();
    } catch (err) {
      setSaving(false);
      const ce = err as CoreError;
      setError(ce?.message ?? 'Export failed');
    }
  }, [noteId, noteTitle, format, onExported, handleClose]);

  if (!open) return null;

  return (
    <div className="modal-overlay" onClick={handleClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <h2 className="modal-title">Export note</h2>
        <p className="modal-subtitle">{noteTitle || 'Untitled'}</p>

        <div className="modal-field">
          <label className="modal-label">Format</label>
          <div className="format-group">
            <button
              type="button"
              className={`format-btn ${format === 'markdown' ? 'is-active' : ''}`}
              onClick={() => setFormat('markdown')}
              aria-pressed={format === 'markdown'}
            >
              Markdown (.md)
            </button>
            <button
              type="button"
              className={`format-btn ${format === 'txt' ? 'is-active' : ''}`}
              onClick={() => setFormat('txt')}
              aria-pressed={format === 'txt'}
            >
              Plain text (.txt)
            </button>
            <button
              type="button"
              className={`format-btn ${format === 'json' ? 'is-active' : ''}`}
              onClick={() => setFormat('json')}
              aria-pressed={format === 'json'}
            >
              JSON (.json)
            </button>
          </div>
        </div>

        {error && <span className="modal-error">{error}</span>}

        <div className="modal-actions">
          <button type="button" className="modal-btn modal-btn--cancel" onClick={handleClose} disabled={saving}>
            Cancel
          </button>
          <button
            type="button"
            className="modal-btn modal-btn--primary"
            onClick={handleExport}
            disabled={saving || !noteId}
          >
            {saving ? 'Exporting…' : 'Export'}
          </button>
        </div>
      </div>
    </div>
  );
}

export default ExportDialog;
