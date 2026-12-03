import { createHash } from 'node:crypto';
import { createFromSource } from 'fumadocs-core/search/server';

import { SEARCH_OPTIONS, type SearchIndex, type SearchPage, type SearchText } from './docs-search';
import { source } from './source';

// The build makes the docs search index (src/lib/docs-search.ts) from the
// Fumadocs search database, so the terms, term counts, and record lengths
// are the database's own. The database options are in
// src/lib/docs-search.ts.

// The parts of the exported database that the index reads.
interface Exported {
  internalDocumentIDStore: { internalIdToId: string[] };
  docs: { count: number; docs: Record<string, StoredRecord> };
  index: {
    avgFieldLength: { content: number };
    fieldLengths: { content: Record<string, number> };
    frequencies: { content: Record<string, Record<string, number>> };
    indexes: { content: { node: TermNode & { postings: Record<string, number[]> } } };
  };
}

interface StoredRecord {
  id: string;
  page_id: string;
  type: 'page' | 'heading' | 'text';
  content: string;
  url: string;
  breadcrumbs?: string[];
  table?: boolean;
}

interface TermNode {
  w: string;
  e: boolean;
  c: [string, TermNode][];
}

// The terms in the order of the database's tree walk: a stack, so each
// node's subtree comes before its earlier siblings. The engine's prefix
// lookup keeps this order, and the scores add up in the same order.
function walkTerms(root: TermNode): string[] {
  const terms: string[] = [];
  const stack = [root];
  while (stack.length > 0) {
    const node = stack.pop()!;
    if (node.e) terms.push(node.w);
    for (const [, child] of node.c) stack.push(child);
  }
  return terms;
}

function fail(message: string): never {
  throw new Error(`docs search index: ${message}`);
}

export interface SearchFiles {
  index: SearchIndex;
  // The text files, by name.
  texts: Map<string, SearchText>;
}

async function build(): Promise<SearchFiles> {
  const exported = (await createFromSource(source, SEARCH_OPTIONS).export()) as unknown as Exported;
  const { docs, count } = exported.docs;
  const ids = exported.internalDocumentIDStore.internalIdToId;
  const lengths = exported.index.fieldLengths.content;
  const frequencies = exported.index.frequencies.content;
  const tree = exported.index.indexes.content.node;

  const pages: SearchPage[] = [];
  const texts = new Map<string, SearchText>();
  let page: SearchPage | undefined;
  let text: SearchText = [];
  const finish = () => {
    if (!page) return;
    const name = createHash('sha256').update(JSON.stringify(text)).digest('hex').slice(0, 16);
    page.text = name;
    texts.set(name, text);
    pages.push(page);
  };

  if (ids.length !== count) fail(`${ids.length} record ids for ${count} records`);
  for (let record = 1; record <= count; record++) {
    const stored = docs[record] ?? fail(`no record ${record}`);
    if (ids[record - 1] !== stored.id) fail(`record ${record} is ${ids[record - 1]}, not ${stored.id}`);
    const length = lengths[record] ?? fail(`no length for record ${record}`);
    if (stored.type === 'page') {
      finish();
      page = {
        url: stored.url,
        title: stored.content,
        breadcrumbs: stored.breadcrumbs ?? [],
        length,
        text: '',
        lead: 0,
        headings: [],
        paragraphs: [],
      };
      text = [];
      if (stored.id !== stored.url || stored.page_id !== stored.url) fail(`page ${stored.id} is not its own url`);
      continue;
    }
    if (!page || stored.page_id !== page.url) fail(`record ${stored.id} is outside its page`);
    const position = page.headings.length + page.paragraphs.length;
    if (stored.id !== `${page.url}#${position}`) fail(`record ${stored.id} is out of order`);
    const anchor = stored.url === page.url ? '' : stored.url.startsWith(`${page.url}#`) ? stored.url.slice(page.url.length + 1) : fail(`record ${stored.id} has url ${stored.url}`);
    if (stored.type === 'heading') {
      if (page.paragraphs.length > page.lead) fail(`heading ${stored.id} follows the page paragraphs`);
      page.headings.push([anchor, stored.content, length]);
    } else {
      // A first record that is a paragraph comes before any heading: it is
      // the page description, or the page has no headings. The engine
      // numbers the records the same way in both cases.
      if (position === 0) page.lead = 1;
      page.paragraphs.push([anchor, length, stored.table ? 1 : 0]);
      text.push(stored.content);
    }
  }
  finish();

  const terms = walkTerms(tree);
  const postings = terms.map((term) => {
    const encoded = tree.postings[term] ?? fail(`no postings for ${term}`);
    if (encoded.length === 0) fail(`no postings for ${term}`);
    const out: number[] = [];
    let record = 0;
    // The database keeps the postings as sorted differences already.
    for (const delta of encoded) {
      record += delta;
      const tf = frequencies[record]?.[term] ?? fail(`no count of ${term} in record ${record}`);
      if (tf === 1) out.push(delta);
      else out.push(-delta, tf);
    }
    return out;
  });
  if (terms.length !== Object.keys(tree.postings).length) fail('the term tree and the postings differ');

  const index: SearchIndex = {
    version: 1,
    count,
    average: exported.index.avgFieldLength.content,
    pages,
    terms,
    postings,
  };
  return { index, texts };
}

let files: Promise<SearchFiles> | undefined;

// searchFiles builds the index and the text files once for each build
// process. The index route and the text route both read them.
export function searchFiles(): Promise<SearchFiles> {
  files ??= build();
  return files;
}
