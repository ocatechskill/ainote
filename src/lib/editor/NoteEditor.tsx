import { useEffect, useRef } from 'react';
import { useEditor, EditorContent, type JSONContent } from '@tiptap/react';
import StarterKit from '@tiptap/starter-kit';
import { TaskList } from '@tiptap/extension-task-list';
import { TaskItem } from '@tiptap/extension-task-item';
import Placeholder from '@tiptap/extension-placeholder';
import Link from '@tiptap/extension-link';

import { DictationSessionExtension } from './dictationSessionExtension';
import { Decoration, DecorationSet } from '@tiptap/pm/view';

export interface NoteEditorProps {
  /** Current note content JSON (ProseMirror document). Controlled externally. */
  contentJson: unknown;
  /** Current note plain text (for search/FTS). Controlled externally. */
  plainText: string;
  /** Current note title. Controlled externally. */
  title: string;
  /** Current dictation session id, or null when not dictating. */
  dictationSessionId: string | null;
  /** Partial dictation text to render as a transient decoration. */
  partialText: string;
  /** Callback when content changes (debounced by caller). */
  onContentChange: (contentJson: unknown, plainText: string) => void;
  /** Whether the editor is disabled (e.g., while loading). */
  disabled?: boolean;
  /** Editor height in CSS units. */
  height?: string;
  /** Optional callback receiving the TipTap editor instance once created. */
  onEditorReady?: (editor: any) => void;
}

/**
 * NoteEditor wraps the TipTap editor with dictation support.
 *
 * Features:
 * - StarterKit + TaskList/TaskItem + Link + Placeholder
 * - Custom `dictationSessionId` paragraph attribute for grouping dictation text
 * - Transient partial-text decoration (not in document, not in undo history)
 * - plainText extraction for FTS
 * - Content change events for debounced autosave by the parent
 */
export function NoteEditor(props: NoteEditorProps) {
  const {
    contentJson,
    plainText,
    title,
    dictationSessionId,
    partialText,
    onContentChange,
    disabled = false,
    height = '100%',
  } = props;

  const editorRef = useRef<any>(null);
  const contentJsonRef = useRef(contentJson);
  const plainTextRef = useRef(plainText);
  const titleRef = useRef(title);
  const partialTextRef = useRef(partialText);
  const onContentChangeRef = useRef(onContentChange);

  contentJsonRef.current = contentJson;
  plainTextRef.current = plainText;
  titleRef.current = title;
  partialTextRef.current = partialText;
  onContentChangeRef.current = onContentChange;

  // ------------------------------------------------------------------
  // Editor creation
  // ------------------------------------------------------------------

  const editor = useEditor(
    {
      extensions: [
        StarterKit.configure({
          history: {},
        }),
        TaskList,
        TaskItem.configure({
          nested: true,
        }),
        Placeholder.configure({
          placeholder: ({ node }: { node: { type: { name: string } } }) => {
            if (node.type.name === 'heading') {
              return 'Type a title…';
            }
            return 'Start typing…';
          },
        }),
        Link.configure({
          openOnClick: false,
          validate: (url: string) => {
            try {
              const parsed = new URL(url);
              return parsed.protocol === 'http:' || parsed.protocol === 'https:';
            } catch {
              return false;
            }
          },
        }),
        DictationSessionExtension.configure({
          onDictationTextChange: () => {
            const editor = editorRef.current;
            if (!editor) return;
            onContentChangeRef.current(editor.getJSON(), editor.getText());
          },
        }),
      ],
      content: (contentJson as JSONContent) || { type: 'doc', content: [] },
      editable: !disabled,
      autofocus: false,
      onUpdate: ({ editor }: { editor: any }) => {
        const json = editor.getJSON();
        const text = editor.getText();
        const jsonStr = JSON.stringify(json);
        if (jsonStr !== contentJsonRef.current || text !== plainTextRef.current) {
          contentJsonRef.current = jsonStr;
          plainTextRef.current = text;
          onContentChangeRef.current(json, text);
        }
      },
    },
    []
  );

  if (editor) {
    editorRef.current = editor;
    props.onEditorReady?.(editor);
  }

  // ------------------------------------------------------------------
  // Sync external content changes into the editor
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!editor) return;
    const editorJsonStr = JSON.stringify(editor.getJSON());
    if (editorJsonStr !== JSON.stringify(contentJson || {})) {
      editor.commands.setContent(contentJson as JSONContent);
    }
  }, [contentJson, editor]);

  // ------------------------------------------------------------------
  // Title input sync (first heading node)
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!editor) return;
    const firstNode = editor.state.doc.firstChild;
    if (firstNode && firstNode.type.name === 'heading') {
      const headingText = firstNode.textContent;
      if (headingText !== title) {
        editor.commands.setHeading({ level: 1 });
        editor.chain().focus().deleteRange({ from: 1, to: firstNode.nodeSize - 1 }).run();
        editor.commands.insertContent(title);
      }
    } else if (title) {
      editor.chain().focus().insertContentAt(0, `<h1>${title}</h1>\n`).run();
    }
  }, [title, editor]);

  // ------------------------------------------------------------------
  // Dictation: set session attribute on paragraphs
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!editor || !dictationSessionId) return;
    editor.chain().focus().command(({ commands }: { commands: any }) => {
      return commands.dictationSession?.setDictationSession(dictationSessionId);
    }).run();
  }, [dictationSessionId, editor]);

  // ------------------------------------------------------------------
  // Partial text decoration
  // ------------------------------------------------------------------

  useEffect(() => {
    if (!editor) return;
    const session = dictationSessionId;
    if (!session || !partialText) {
      const tr = editor.state.tr;
      (tr as any).setMeta?.('dictationSessionDecorations', DecorationSet.empty);
      editor.view.dispatch(tr);
      return;
    }

    const { doc } = editor.state;
    const decorations: Decoration[] = [];
    doc.descendants((node, pos) => {
      if (node.type.name === 'paragraph' && node.attrs.dictationSessionId === session) {
        const end = pos + node.nodeSize - 2;
        if (end > pos + 1) {
          decorations.push(Decoration.inline(end - 1, end, { class: 'dictation-partial' }));
        }
      }
    });

    const tr = editor.state.tr;
    (tr as any).setMeta?.('dictationSessionDecorations', DecorationSet.create(doc, decorations));
    editor.view.dispatch(tr);
  }, [dictationSessionId, partialText, editor]);

  // ------------------------------------------------------------------
  // Render
  // ------------------------------------------------------------------

  return (
    <div className="note-editor" style={{ height }}>
      <EditorContent editor={editor} className="note-editor-content" />
    </div>
  );
}

export default NoteEditor;
