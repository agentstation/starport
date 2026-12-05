import { describe, expect, it } from 'vitest';

import {
  ROWS_PER_PAGE,
  type SearchOutcome,
  markTerms,
  searchKey,
  searchPick,
  searchRows,
  searchView,
} from '../src/lib/docs-search-view';

const scim = { id: 'identity', url: '/docs/operate-starport/identity' };
const audit = { id: 'audit', url: '/docs/operate-starport/audit' };
const done: SearchOutcome<typeof scim> = { query: 'SCIM', items: [scim, audit] };

describe('searchView', () => {
  it('makes the first result active when the results match the input', () => {
    const view = searchView('SCIM', done, undefined);
    expect(view).toMatchObject({ loading: false, active: scim, status: '2 results' });
    expect(searchKey(view, 'Enter')).toEqual({ open: scim });
  });

  it('keeps the active result that the reader chose', () => {
    expect(searchView('SCIM', done, 'audit').active).toBe(audit);
  });

  it('wraps the arrow keys at both ends of the list', () => {
    const view = searchView('SCIM', done, 'audit');
    expect(searchKey(view, 'ArrowDown')).toEqual({ move: scim });
    expect(searchKey(searchView('SCIM', done, 'identity'), 'ArrowUp')).toEqual({ move: audit });
  });

  // The reader replaced SCIM with backup and pressed Enter before the new
  // search ended. Enter opened the SCIM result.
  it('opens nothing on Enter while the results are for an earlier text', () => {
    const view = searchView('backup', done, 'identity');
    expect(view).toMatchObject({ loading: true, items: [scim, audit], status: 'Searching' });
    expect(view.active).toBeUndefined();
    expect(searchKey(view, 'Enter')).toBeUndefined();
    expect(searchKey(view, 'ArrowDown')).toBeUndefined();
    expect(searchKey(view, 'ArrowUp')).toBeUndefined();
  });

  // The reader replaced SCIM with backup and clicked the SCIM row before the
  // new search ended. The click opened the SCIM result.
  it('opens nothing on a click while the results are for an earlier text', () => {
    expect(searchPick(searchView('backup', done, undefined), scim)).toBeUndefined();
    expect(searchPick(searchView('SCIM', done, undefined), audit)).toBe(audit);
  });

  it('opens nothing on Enter before the first results arrive', () => {
    const view = searchView('backup', undefined, undefined);
    expect(view).toMatchObject({ loading: true, items: undefined, active: undefined });
    expect(searchKey(view, 'Enter')).toBeUndefined();
  });

  it('shows no results and no status for an empty input', () => {
    expect(searchView('  ', done, 'identity')).toMatchObject({ loading: false, items: undefined, active: undefined, status: '' });
  });

  it('reports a failed search', () => {
    const view = searchView('SCIM', { query: 'SCIM', failed: true }, undefined);
    expect(view).toMatchObject({ failed: true, status: 'Search is not available' });
    expect(searchKey(view, 'Enter')).toBeUndefined();
  });
});

describe('searchRows', () => {
  const page = (id: string) => ({ id, type: 'page', url: `/docs/${id}` });
  const text = (pageId: string, n: number) => ({ id: `${pageId}-${n}`, type: 'text', url: `/docs/${pageId}#${n}` });
  const results = [
    page('keys'),
    ...[1, 2, 3, 4, 5].map((n) => text('keys', n)),
    page('audit'),
    text('audit', 1),
  ];

  // A page with many matches pushed the other pages out of the list.
  it('shows at most three rows of a page, then a more row', () => {
    const rows = searchRows(results, new Set());
    expect(rows.map((row) => row.id)).toEqual(['keys', 'keys-1', 'keys-2', 'keys-3', 'keys#more', 'audit', 'audit-1']);
    expect(rows[1 + ROWS_PER_PAGE]).toEqual({ id: 'keys#more', type: 'more', page: 'keys', url: '/docs/keys', hidden: 2 });
  });

  it('shows every row of an expanded page and no more row', () => {
    const rows = searchRows(results, new Set(['keys']));
    expect(rows).toEqual(results);
  });

  it('adds no more row to a page with three rows or fewer', () => {
    const short = [page('audit'), text('audit', 1), text('audit', 2), text('audit', 3)];
    expect(searchRows(short, new Set())).toEqual(short);
  });
});

describe('markTerms', () => {
  it('marks each word that starts with a token, in any case', () => {
    expect(markTerms('Rotate an API key; keys rotate.', ['key', 'rotate'])).toEqual([
      { text: 'Rotate', mark: true },
      { text: ' an API ', mark: false },
      { text: 'key', mark: true },
      { text: '; ', mark: false },
      { text: 'key', mark: true },
      { text: 's ', mark: false },
      { text: 'rotate', mark: true },
      { text: '.', mark: false },
    ]);
  });

  it('does not mark a token inside a word', () => {
    expect(markTerms('monkey', ['key'])).toEqual([{ text: 'monkey', mark: false }]);
  });

  it('prefers the longer token where two tokens match', () => {
    expect(markTerms('keyring', ['key', 'keyring'])).toEqual([{ text: 'keyring', mark: true }]);
  });

  it('treats regular expression characters in a token as text', () => {
    expect(markTerms('a.b and axb', ['a.b'])).toEqual([
      { text: 'a.b', mark: true },
      { text: ' and axb', mark: false },
    ]);
  });

  it('returns the text unmarked when there are no tokens', () => {
    expect(markTerms('SCIM', [])).toEqual([{ text: 'SCIM', mark: false }]);
  });
});
