import { describe, expect, it } from 'vitest';

import { type SearchOutcome, searchKey, searchPick, searchView } from '../src/lib/docs-search-view';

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
