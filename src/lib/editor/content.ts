import type { JSONContent } from '@tiptap/react';

export const EMPTY_DOC: JSONContent = { type: 'doc', content: [] };

function parseJsonDocText(text: string): JSONContent | null {
  const trimmed = text.trim();
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) return null;
  try {
    const parsed = JSON.parse(trimmed);
    if (parsed && typeof parsed === 'object' && (parsed as { type?: unknown }).type === 'doc') {
      return parsed as JSONContent;
    }
  } catch {
    // Not JSON — ordinary editor text.
  }
  return null;
}

/**
 * Normalize stored note content into a TipTap JSON document.
 *
 * Older builds saved the document as a JSON string (and on each save wrapped
 * that string again as a paragraph of text). Unwrap any number of those
 * layers so existing notes open correctly and are re-saved as clean JSON.
 */
export function normalizeNoteContent(raw: unknown): JSONContent {
  let value: unknown = raw;

  for (let depth = 0; depth < 48; depth += 1) {
    if (typeof value === 'string') {
      const rawText = value;
      try {
        value = JSON.parse(rawText);
        continue;
      } catch {
        const text = rawText.trim();
        return text
          ? { type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: rawText }] }] }
          : EMPTY_DOC;
      }
    }

    if (value && typeof value === 'object' && (value as { type?: unknown }).type === 'doc') {
      const doc = value as JSONContent;
      const content = doc.content;
      if (Array.isArray(content) && content.length === 1 && content[0]?.type === 'paragraph') {
        const inline = content[0].content;
        if (
          Array.isArray(inline) &&
          inline.length === 1 &&
          inline[0]?.type === 'text' &&
          typeof inline[0].text === 'string'
        ) {
          const inner = parseJsonDocText(inline[0].text);
          if (inner) {
            value = inner;
            continue;
          }
        }
      }
      return doc;
    }

    break;
  }

  return EMPTY_DOC;
}
