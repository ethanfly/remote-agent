// SPDX-License-Identifier: AGPL-3.0-only
// Kettu, Copyright (C) 2026 Amigoer. See README.md and ../../public/Kettu-LICENSE.txt.
// Remote Agent, 2026-12-31: extracted the three formatting functions from
// src/renderer/src/features/session/selection-quote.ts; omitted thread lookup.

/** Normalizes line breaks, collapses excessive blank lines, and trims outer whitespace. */
export function normalizeQuoteText(text: string): string {
  return text
    .replace(/\r\n?/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
}

export function formatSelectionQuoteBlock(text: string): string {
  const normalized = normalizeQuoteText(text)
  if (!normalized) return ''
  return normalized
    .split('\n')
    .map((line) => (line.trim() === '' ? '>' : `> ${line}`))
    .join('\n')
}

export function formatSelectionQuote(text: string): string {
  const block = formatSelectionQuoteBlock(text)
  return block ? `${block}\n\n` : ''
}
