// SPDX-License-Identifier: AGPL-3.0-only
// Kettu, Copyright (C) 2026 Amigoer. See README.md and ../../public/Kettu-LICENSE.txt.
// Remote Agent, 2026-12-31: extracted local ranking and highlighting from
// src/shared/global-search.ts, restricted kinds and adapted the import path.
import { fold, foldBulk, foldText, queryWords } from './search-fold.ts'

type GlobalSearchKind = 'action' | 'session' | 'project'

export function haystackOf(...parts: readonly (string | null | undefined)[]): string {
  return foldBulk(parts.filter(Boolean).join('\n'))
}

export function matchesSearchWords(haystack: string, words: readonly string[]): boolean {
  return words.every((word) => haystack.includes(word))
}

/** The text cut around the words, each run flagged as a match or not. */
export function markParts(
  text: string,
  words: readonly string[],
): { text: string; match: boolean }[] {
  if (words.length === 0) return [{ text, match: false }]
  const folded = fold(text)
  const marked = new Array<boolean>(text.length).fill(false)
  for (const word of words) {
    if (!word) continue
    for (let at = folded.text.indexOf(word); at >= 0; at = folded.text.indexOf(word, at + 1)) {
      marked.fill(true, folded.from[at]!, folded.from[at + word.length]!)
    }
  }
  const parts: { text: string; match: boolean }[] = []
  for (let i = 0; i < text.length; i++) {
    const last = parts.at(-1)
    if (last && last.match === marked[i]) last.text += text[i]
    else parts.push({ text: text[i]!, match: marked[i]! })
  }
  return parts
}

export interface SearchableEntry {
  kind: GlobalSearchKind
  title: string
  haystack: string
  primary?: string
  exactTerms?: readonly string[]
  at: number
}

export function searchMatchScore(
  entry: SearchableEntry,
  foldedQuery: string,
  words: readonly string[],
): number {
  if (words.length === 0) return 0
  const primary = entry.primary ?? foldText(entry.title)
  if (foldedQuery) {
    if (primary === foldedQuery) return 3
    if (entry.exactTerms?.some((term) => term === foldedQuery)) return 3
    if (
      entry.primary !== undefined &&
      !entry.exactTerms &&
      primary.includes('\n') &&
      foldText(entry.title) === foldedQuery
    ) {
      return 3
    }
  }
  if (words.every((word) => primary.includes(word))) return 2
  return 1
}

export function filterSearchEntries<T extends SearchableEntry>(
  entries: readonly T[],
  words: readonly string[],
): T[] {
  if (words.length === 0) return [...entries]
  return entries.filter((entry) => matchesSearchWords(entry.haystack, words))
}

/** Sorts entries by match relevance tier first (when a query is active), then recency descending. */
export function sortSearchEntries<T extends SearchableEntry>(
  entries: T[],
  query: string,
  words: readonly string[],
): T[] {
  if (words.length === 0) {
    return entries.sort((a, b) => b.at - a.at)
  }
  const foldedQuery = queryWords(query).join(' ')
  const scored = entries.map((entry, index) => ({
    entry,
    score: searchMatchScore(entry, foldedQuery, words),
    index,
  }))
  scored.sort((a, b) => {
    const scoreDiff = b.score - a.score
    if (scoreDiff !== 0) return scoreDiff
    const atDiff = b.entry.at - a.entry.at
    if (atDiff !== 0) return atDiff
    return a.index - b.index
  })
  for (let i = 0; i < scored.length; i++) {
    entries[i] = scored[i]!.entry
  }
  return entries
}
