// The state that the search dialog shows: the results for the text in the
// input, the active option, the status line, and the effect of each key.
//
// A search runs after each change to the input. Until it ends, the list
// keeps the results of the previous text, so the dialog does not flash. Those
// results are stale: no option is active, and the arrow keys, Enter, and a
// click do nothing, because the reader cannot know which result would open.

export type SearchOutcome<T> = { query: string; items: T[] } | { query: string; failed: true };

export interface SearchView<T> {
  // A search for the text in the input runs.
  loading: boolean;
  // The results on screen. While a search runs, these are the stale results.
  items?: T[];
  failed: boolean;
  // The option that Enter opens. It is undefined while a search runs.
  active?: T;
  status: string;
}

export function searchView<T extends { id: string }>(
  query: string,
  outcome: SearchOutcome<T> | undefined,
  activeId: string | undefined,
): SearchView<T> {
  const searching = query.trim() !== '';
  const loading = searching && outcome?.query !== query;
  const items = searching && outcome && 'items' in outcome ? outcome.items : undefined;
  const failed = searching && !loading && outcome !== undefined && 'failed' in outcome;
  const active = loading ? undefined : (items?.find((item) => item.id === activeId) ?? items?.[0]);

  let status = '';
  if (loading) status = 'Searching';
  else if (failed) status = 'Search is not available';
  else if (items) status = items.length === 0 ? 'No results found' : `${items.length} results`;

  return { loading, items, failed, active, status };
}

// The result that a click or a pointer opens or makes active, or undefined
// while a search runs: a stale result must not open for the new text.
export function searchPick<T>(view: SearchView<T>, item: T): T | undefined {
  return view.loading ? undefined : item;
}

export type SearchKeyAction<T> = { move: T } | { open: T };

// The effect of a key in the input, or undefined when the key does nothing
// in the list.
export function searchKey<T>(view: SearchView<T>, key: string): SearchKeyAction<T> | undefined {
  const { items, active } = view;
  if (!items || items.length === 0 || !active) return undefined;
  if (key === 'ArrowDown' || key === 'ArrowUp') {
    const index = items.indexOf(active) + (key === 'ArrowDown' ? 1 : -1);
    return { move: items.at(index % items.length)! };
  }
  if (key === 'Enter') return { open: active };
  return undefined;
}

// A page shows at most this many of its matching headings and paragraphs.
// The rest wait behind one "more" row, so one page cannot fill the list.
export const ROWS_PER_PAGE = 3;

// The row that stands for the hidden rows of a page. Opening it shows them.
export interface MoreRow {
  id: string;
  type: 'more';
  // The id of the page row.
  page: string;
  url: string;
  hidden: number;
}

// The rows that the list shows for search results, which come as each page
// row followed by its own rows. A page in `expanded` shows all its rows.
export function searchRows<T extends { id: string; type: string; url: string }>(
  items: readonly T[],
  expanded: ReadonlySet<string>,
): (T | MoreRow)[] {
  const rows: (T | MoreRow)[] = [];
  let page: T | undefined;
  let shown = 0;
  let hidden = 0;
  const close = () => {
    if (page && hidden > 0) rows.push({ id: `${page.id}#more`, type: 'more', page: page.id, url: page.url, hidden });
  };
  for (const item of items) {
    if (item.type === 'page') {
      close();
      page = item;
      shown = 0;
      hidden = 0;
      rows.push(item);
    } else if (!page || expanded.has(page.id) || shown < ROWS_PER_PAGE) {
      shown++;
      rows.push(item);
    } else {
      hidden++;
    }
  }
  close();
  return rows;
}

// The characters of a search token, as the tokenizer in docs-search.ts
// splits them.
const WORD = String.raw`[\p{L}\p{M}0-9_'-]`;

// The parts of a text, with `mark` on each place where a word starts with
// one of the search tokens. The match ignores case, as the search does.
export function markTerms(text: string, tokens: readonly string[]): { text: string; mark: boolean }[] {
  const terms = tokens.filter(Boolean).toSorted((a, b) => b.length - a.length);
  if (terms.length === 0) return text ? [{ text, mark: false }] : [];
  const pattern = new RegExp(
    `(?<!${WORD})(?:${terms.map((term) => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})`,
    'giu',
  );
  const parts: { text: string; mark: boolean }[] = [];
  let at = 0;
  for (const match of text.matchAll(pattern)) {
    if (match.index > at) parts.push({ text: text.slice(at, match.index), mark: false });
    parts.push({ text: match[0], mark: true });
    at = match.index + match[0].length;
  }
  if (at < text.length) parts.push({ text: text.slice(at), mark: false });
  return parts;
}
