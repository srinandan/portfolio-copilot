/**
 * Copyright 2026 Google LLC
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

export type InlineToken =
  | { type: 'text'; text: string }
  | { type: 'strong'; children: InlineToken[] }
  | { type: 'em'; children: InlineToken[] }
  | { type: 'code'; text: string }
  | { type: 'link'; label: string; href: string };

export interface MarkdownListItem {
  tokens: InlineToken[];
  children: MarkdownListItem[];
}

export type TableAlign = 'left' | 'center' | 'right';

export type MarkdownBlock =
  | { type: 'heading'; level: number; tokens: InlineToken[] }
  | { type: 'paragraph'; tokens: InlineToken[] }
  | { type: 'hr' }
  | { type: 'code'; language: string; text: string }
  | { type: 'blockquote'; tokens: InlineToken[] }
  | { type: 'list'; ordered: boolean; items: MarkdownListItem[] }
  | { type: 'table'; headers: InlineToken[][]; alignments: TableAlign[]; rows: InlineToken[][][] };

const ALLOWED_LINK_HOSTS = new Set([
  'sec.gov',
  'www.sec.gov',
  'efts.sec.gov',
  'investor.gov',
  'www.investor.gov',
  'finra.org',
  'www.finra.org',
  'irs.gov',
  'www.irs.gov',
  'federalreserve.gov',
  'www.federalreserve.gov',
  'github.com',
  'raw.githubusercontent.com',
  'finance.yahoo.com',
  'alpaca.markets',
  'docs.alpaca.markets'
]);

export function isSafeHttpUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw.trim());
    if (parsed.protocol !== 'https:') {
      return false;
    }
    return ALLOWED_LINK_HOSTS.has(parsed.hostname.toLowerCase());
  } catch {
    return false;
  }
}

export function parseInline(text: string): InlineToken[] {
  const tokens: InlineToken[] = [];
  let i = 0;
  let plain = '';

  const flushPlain = () => {
    if (plain) {
      tokens.push({ type: 'text', text: plain });
      plain = '';
    }
  };

  while (i < text.length) {
    // Inline code: `...`
    if (text[i] === '`') {
      const end = text.indexOf('`', i + 1);
      if (end > i + 1) {
        flushPlain();
        tokens.push({ type: 'code', text: text.slice(i + 1, end) });
        i = end + 1;
        continue;
      }
    }

    // Link: [label](url)
    if (text[i] === '[') {
      const closeBracket = text.indexOf(']', i + 1);
      if (closeBracket > i + 1 && text[closeBracket + 1] === '(') {
        const closeParen = text.indexOf(')', closeBracket + 2);
        if (closeParen > closeBracket + 2) {
          const label = text.slice(i + 1, closeBracket);
          const href = text.slice(closeBracket + 2, closeParen).trim();
          if (isSafeHttpUrl(href)) {
            flushPlain();
            tokens.push({ type: 'link', label, href });
            i = closeParen + 1;
            continue;
          }
        }
      }
    }

    // Bold: **...**
    if (text[i] === '*' && text[i + 1] === '*') {
      const end = text.indexOf('**', i + 2);
      if (end > i + 2) {
        flushPlain();
        tokens.push({ type: 'strong', children: parseInline(text.slice(i + 2, end)) });
        i = end + 2;
        continue;
      }
    }

    // Italic: *...* (require non-space after opening * to avoid matching bare bullet/math)
    if (text[i] === '*' && text[i + 1] !== '*' && text[i + 1] && !/\s/.test(text[i + 1])) {
      let end = text.indexOf('*', i + 1);
      while (end > i + 1 && text[end - 1] === ' ') {
        end = text.indexOf('*', end + 1);
      }
      if (end > i + 1) {
        flushPlain();
        tokens.push({ type: 'em', children: parseInline(text.slice(i + 1, end)) });
        i = end + 1;
        continue;
      }
    }

    plain += text[i];
    i += 1;
  }

  flushPlain();
  return tokens;
}

const HEADING_RE = /^(#{1,6})\s+(.*)$/;
const HR_RE = /^\s*(?:---+|\*\*\*+|___+)\s*$/;
const FENCE_RE = /^\s*```(\S*)\s*$/;
const UL_RE = /^(\s*)[*-]\s+(.*)$/;
const OL_RE = /^(\s*)\d+\.\s+(.*)$/;
const TABLE_SEP_RE = /^\s*\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)+\|?\s*$/;

function splitTableRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith('|')) trimmed = trimmed.slice(1);
  if (trimmed.endsWith('|')) trimmed = trimmed.slice(0, -1);
  return trimmed.split('|').map((c) => c.trim());
}

function parseTableAlignments(line: string): TableAlign[] {
  return splitTableRow(line).map((cell) => {
    const left = cell.startsWith(':');
    const right = cell.endsWith(':');
    if (left && right) return 'center';
    if (right) return 'right';
    return 'left';
  });
}

function isTableStart(lines: string[], idx: number): boolean {
  if (idx + 1 >= lines.length) return false;
  if (!lines[idx].includes('|')) return false;
  return TABLE_SEP_RE.test(lines[idx + 1]);
}

function isBlockStart(lines: string[], idx: number): boolean {
  const line = lines[idx];
  return (
    !line.trim() ||
    HEADING_RE.test(line) ||
    HR_RE.test(line) ||
    FENCE_RE.test(line) ||
    UL_RE.test(line) ||
    OL_RE.test(line) ||
    line.trimStart().startsWith('> ') ||
    isTableStart(lines, idx)
  );
}

export function parseMarkdown(input: string): MarkdownBlock[] {
  if (!input) return [];
  const lines = input.replace(/\r\n/g, '\n').split('\n');
  const blocks: MarkdownBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    if (!line.trim()) {
      i += 1;
      continue;
    }

    // Fenced code block
    const fenceMatch = line.match(FENCE_RE);
    if (fenceMatch) {
      const language = fenceMatch[1] || '';
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !FENCE_RE.test(lines[i])) {
        codeLines.push(lines[i]);
        i += 1;
      }
      if (i < lines.length) i += 1; // skip closing fence
      blocks.push({ type: 'code', language, text: codeLines.join('\n') });
      continue;
    }

    // Horizontal rule
    if (HR_RE.test(line)) {
      blocks.push({ type: 'hr' });
      i += 1;
      continue;
    }

    // Heading
    const headingMatch = line.match(HEADING_RE);
    if (headingMatch) {
      blocks.push({
        type: 'heading',
        level: headingMatch[1].length,
        tokens: parseInline(headingMatch[2].trim())
      });
      i += 1;
      continue;
    }

    // GFM Table
    if (isTableStart(lines, i)) {
      const headers = splitTableRow(lines[i]).map((cell) => parseInline(cell));
      const alignments = parseTableAlignments(lines[i + 1]);
      i += 2;
      const rows: InlineToken[][][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
        rows.push(splitTableRow(lines[i]).map((cell) => parseInline(cell)));
        i += 1;
      }
      blocks.push({ type: 'table', headers, alignments, rows });
      continue;
    }

    // Blockquote
    if (line.trimStart().startsWith('> ')) {
      const quoteLines: string[] = [];
      while (i < lines.length && lines[i].trimStart().startsWith('> ')) {
        quoteLines.push(lines[i].trimStart().slice(2));
        i += 1;
      }
      blocks.push({ type: 'blockquote', tokens: parseInline(quoteLines.join(' ')) });
      continue;
    }

    // Unordered or ordered list (with 1-level nested bullet support)
    const ulMatch = line.match(UL_RE);
    const olMatch = !ulMatch ? line.match(OL_RE) : null;
    if (ulMatch || olMatch) {
      const ordered = Boolean(olMatch);
      const baseIndent = (ulMatch ? ulMatch[1] : olMatch![1]).length;
      const items: MarkdownListItem[] = [];

      while (i < lines.length) {
        const cur = lines[i];
        const mUl = cur.match(UL_RE);
        const mOl = !mUl ? cur.match(OL_RE) : null;
        if (!mUl && !mOl) break;

        const indent = (mUl ? mUl[1] : mOl![1]).length;
        const text = (mUl ? mUl[2] : mOl![2]).trim();

        if (indent > baseIndent && items.length > 0) {
          items[items.length - 1].children.push({ tokens: parseInline(text), children: [] });
          i += 1;
          continue;
        }
        if ((ordered && !mOl) || (!ordered && !mUl)) {
          break;
        }
        items.push({ tokens: parseInline(text), children: [] });
        i += 1;
      }

      blocks.push({ type: 'list', ordered, items });
      continue;
    }

    // Paragraph: collect contiguous plain lines
    const paraLines: string[] = [line.trim()];
    i += 1;
    while (i < lines.length && !isBlockStart(lines, i)) {
      paraLines.push(lines[i].trim());
      i += 1;
    }
    blocks.push({ type: 'paragraph', tokens: parseInline(paraLines.join(' ')) });
  }

  return blocks;
}
