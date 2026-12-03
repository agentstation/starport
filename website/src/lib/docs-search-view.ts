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
