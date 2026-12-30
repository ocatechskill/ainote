import { Extension } from '@tiptap/core';
import { Plugin, PluginKey } from '@tiptap/pm/state';
import { DecorationSet } from '@tiptap/pm/view';

/**
 * dictationSession extension.
 *
 * Adds a `dictationSessionId` attribute to paragraph nodes so transcribed
 * text from a dictation session can be grouped into its own paragraph(s).
 * Provides commands:
 *   - setDictationSession(id): mark the current selection's paragraph(s)
 *   - clearDictationSession(): remove the attribute from selection
 *   - insertDictationText(sessionId, text): append committed dictation text
 *
 * Transient partial dictation text is rendered via ProseMirror decorations
 * managed by the component (not stored in the document), so it doesn't
 * pollute undo history.
 */

export interface DictationSessionExtensionOptions {
  /** Callback when dictation text changes in the editor. */
  onDictationTextChange?: (sessionId: string, text: string) => void;
}

export const DictationSessionExtension = Extension.create<DictationSessionExtensionOptions>({
  name: 'dictationSession',

  addOptions() {
    return {
      onDictationTextChange: undefined,
    };
  },

  addCommands() {
    return {
      setDictationSession:
        (sessionId: string) =>
        ({ tr, dispatch }) => {
          if (!dispatch) return false;
          const { selection } = tr;
          const { from, to } = selection;

          tr.doc.nodesBetween(from, to, (node, pos) => {
            if (node.type.name === 'paragraph') {
              tr.setNodeMarkup(pos, undefined, {
                ...node.attrs,
                dictationSessionId: sessionId,
              });
            }
            return true;
          });

          dispatch(tr);
          return true;
        },

      clearDictationSession:
        () =>
        ({ tr, dispatch }) => {
          if (!dispatch) return false;
          const { selection } = tr;
          const { from, to } = selection;

          tr.doc.nodesBetween(from, to, (node, pos) => {
            if (node.type.name === 'paragraph' && node.attrs.dictationSessionId) {
              const { dictationSessionId, ...rest } = node.attrs;
              tr.setNodeMarkup(pos, undefined, rest);
            }
            return true;
          });

          dispatch(tr);
          return true;
        },

      insertDictationText:
        (sessionId: string, text: string) =>
        ({ tr, dispatch }) => {
          if (!dispatch || !text) return false;

          const { selection } = tr;
          const { from } = selection;

          // Find the paragraph at or before the cursor that has this session id.
          let targetEnd: number | null = null;
          tr.doc.nodesBetween(0, tr.doc.content.size, (node, pos) => {
            if (
              targetEnd === null &&
              node.type.name === 'paragraph' &&
              node.attrs.dictationSessionId === sessionId &&
              pos < from
            ) {
              // End of this paragraph's text content (exclude closing token)
              targetEnd = pos + node.nodeSize - 2;
            }
            return true;
          });

          if (targetEnd === null) {
            // Insert a new paragraph at cursor position.
            const schema = tr.doc.type.schema;
            const paragraph = schema.nodes.paragraph.create({
              dictationSessionId: sessionId,
            });
            tr.insert(from, paragraph);
            // Insert text inside the new paragraph (after open token, before close).
            tr.insert(from + 1, schema.text(text));
          } else {
            const separator = targetEnd > 0 ? ' ' : '';
            const schema = tr.doc.type.schema;
            tr.insert(targetEnd, schema.text(separator + text));
          }

          dispatch(tr);
          return true;
        },
    };
  },
});

declare module '@tiptap/core' {
  interface Commands<ReturnType> {
    dictationSession: {
      setDictationSession: (sessionId: string) => ReturnType;
      clearDictationSession: () => ReturnType;
      insertDictationText: (sessionId: string, text: string) => ReturnType;
    };
  }
}

// Plugin key used by components to manage partial-text decorations.
export const dictationSessionPluginKey = new PluginKey('dictationSessionDecorations');

/**
 * Creates the plugin that holds partial-text decorations for a dictation
 * session. Components should add this to their editor extensions.
 */
export function createDictationDecorationPlugin() {
  return new Plugin({
    key: dictationSessionPluginKey,
    state: {
      init: () => DecorationSet.empty,
      apply: () => DecorationSet.empty,
    },
    props: {
      decorations: (state) => {
        return dictationSessionPluginKey.getState(state);
      },
    },
  });
}

/**
 * Sets partial-text decorations for the current dictation session.
 * Call this from the component on every partial update.
 */
export function setPartialTextDecorations(
  tr: { setMeta: (key: string | PluginKey, value: unknown) => void },
  decorations: DecorationSet
) {
  tr.setMeta(dictationSessionPluginKey, decorations);
}
