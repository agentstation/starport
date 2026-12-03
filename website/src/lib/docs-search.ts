// The docs search: the format of the index that the build writes, and the
// engine that the search dialog runs on it in the browser.
//
// The first query loads the index alone: the page titles and breadcrumbs,
// the section headings, the term postings, and the length of each record.
// It holds no paragraph text. The text of each page is a separate file, and
// the dialog loads it only for the pages in the results.
//
// The build makes the index from the Fumadocs search database (zbsearch),
// with the same terms, term counts, and record lengths. The engine ranks the
// records as Fumadocs ranks them in that database: the same tokens, prefix
// matches, BM25 scores, prefix demotion, order, page groups, and limits. The
// site build test runs both on the same records and compares the results.

export const SEARCH_INDEX_URL = '/docs/search.json';

// The database indexes the content and the page of each record alone: the
// dialog searches the content and groups the results by page. Fumadocs
// passes these options to the database after its own schema, so the schema
// here replaces the default one. The option types leave the schema out, so
// the options are a variable and not an object literal. The database has no
// sort tables, which the engine never reads. The build and the build test
// make the database with these options.
export const SEARCH_OPTIONS = {
  language: 'english',
  sort: { enabled: false },
  schema: { content: 'string', page_id: 'string' },
} as const;

// The url of a file of page text. The name is a hash of the text, so a
// browser that holds an earlier index never reads the wrong text.
export function searchTextUrl(name: string): string {
  return `/docs/search-text/${name}.json`;
}

// A heading: its anchor, its text, and its length in tokens.
export type SearchHeading = [anchor: string, title: string, length: number];

// A paragraph: the anchor of its section ('' for the page top), its length
// in tokens, and 1 when it is a table.
export type SearchParagraph = [anchor: string, length: number, table: 0 | 1];

export interface SearchPage {
  url: string;
  title: string;
  breadcrumbs: string[];
  // The title length in tokens.
  length: number;
  // The name of the file with the text of the paragraphs, in order.
  text: string;
  // 1 when the first paragraph is the page description. The database puts
  // it before the headings; the other paragraphs come after them.
  lead: 0 | 1;
  headings: SearchHeading[];
  paragraphs: SearchParagraph[];
}

export interface SearchIndex {
  version: 1;
  // The number of records (pages, headings, and paragraphs).
  count: number;
  // The average record length in tokens.
  average: number;
  pages: SearchPage[];
  // The terms, in the order in which the database walks its term tree.
  terms: string[];
  // For each term, the records that hold it: the difference from the
  // previous record number. A negative difference is followed by the term
  // count in that record; the count is 1 otherwise.
  postings: number[][];
}

// The text of a page's paragraphs, in index order.
export type SearchText = string[];

export type SearchResult =
  | { id: string; type: 'page'; url: string; title: string; breadcrumbs: string[] }
  | { id: string; type: 'heading'; url: string; title: string }
  | { id: string; type: 'text'; url: string; page: number; paragraph: number; table: boolean };

// The database scores with BM25 (k1 1.2, b 0.75, delta 0.5), and a term
// that only starts with a query token scores at half weight or less.
const K = 1.2;
const B = 0.75;
const D = 0.5;
const PREFIX_DEMOTION = 0.5;
// The Fumadocs search keeps 8 records for each page and 60 results in all.
const PER_PAGE = 8;
const LIMIT = 60;

// The word characters of the database's English tokenizer: every letter and
// mark, the digits, '_', "'", and '-'.
const SEPARATORS = /[^\p{L}\p{M}0-9_'-]+/u;
const EDGE_PUNCTUATION = /^['-]+|['-]+$/g;
const FOLDABLE = /[À-ſ]/;
const MARKS = /\p{M}/gu;

// tokenize splits a query as the database's tokenizer does: lower case,
// split at separators, trim edge "'" and "-", fold Latin accents, and keep
// each token once.
export function tokenize(query: string): string[] {
  const tokens = new Set<string>();
  for (const part of query.toLowerCase().split(SEPARATORS)) {
    let token = part.replace(EDGE_PUNCTUATION, '');
    if (FOLDABLE.test(token)) {
      token = token.replace(/[À-ſ]/g, (c) => c.normalize('NFD').replace(MARKS, ''));
    }
    if (token) tokens.add(token);
  }
  return [...tokens];
}

function idf(frequency: number, count: number): number {
  return Math.log(1 + (count - frequency + 0.5) / (frequency + 0.5));
}

// The weight of a term that only starts with the query token: half, and no
// more than the token's own rarity allows.
function demotion(tokenFrequency: number | undefined, termFrequency: number, count: number): number {
  if (tokenFrequency === undefined) return PREFIX_DEMOTION;
  const termIdf = idf(termFrequency, count);
  if (!termIdf) return PREFIX_DEMOTION;
  return PREFIX_DEMOTION * Math.min(1, idf(tokenFrequency, count) / termIdf);
}

interface Postings {
  records: Uint32Array;
  counts: Uint32Array;
}

export class DocsSearch {
  readonly index: SearchIndex;
  // For each record number: its page, its kind (0 page, 1 heading, 2
  // paragraph), its heading or paragraph number, and its length.
  private readonly page: Uint16Array;
  private readonly kind: Uint8Array;
  private readonly item: Uint16Array;
  private readonly position: Uint16Array;
  private readonly length: Uint32Array;
  private readonly postings = new Map<number, Postings>();
  private readonly termNumber = new Map<string, number>();

  constructor(index: SearchIndex) {
    this.index = index;
    const size = index.count + 1;
    this.page = new Uint16Array(size);
    this.kind = new Uint8Array(size);
    this.item = new Uint16Array(size);
    this.position = new Uint16Array(size);
    this.length = new Uint32Array(size);
    let record = 1;
    index.pages.forEach((page, p) => {
      const add = (kind: number, item: number, length: number, position: number) => {
        this.page[record] = p;
        this.kind[record] = kind;
        this.item[record] = item;
        this.length[record] = length;
        this.position[record] = position;
        record++;
      };
      add(0, 0, page.length, 0);
      let position = 0;
      if (page.lead) add(2, 0, page.paragraphs[0][1], position++);
      page.headings.forEach((heading, h) => add(1, h, heading[2], position++));
      for (let i = page.lead; i < page.paragraphs.length; i++) add(2, i, page.paragraphs[i][1], position++);
    });
    if (record !== size) throw new Error(`search index lists ${record - 1} records, not ${index.count}`);
    index.terms.forEach((term, i) => this.termNumber.set(term, i));
  }

  private termPostings(term: number): Postings {
    let decoded = this.postings.get(term);
    if (decoded) return decoded;
    const encoded = this.index.postings[term];
    const records: number[] = [];
    const counts: number[] = [];
    let record = 0;
    for (let i = 0; i < encoded.length; i++) {
      const delta = encoded[i];
      record += Math.abs(delta);
      records.push(record);
      counts.push(delta < 0 ? encoded[++i] : 1);
    }
    decoded = { records: Uint32Array.from(records), counts: Uint32Array.from(counts) };
    this.postings.set(term, decoded);
    return decoded;
  }

  // The terms that start with the token, in the order of the database's
  // own lookup: an object's keys put integer keys first, in numeric order.
  private matches(token: string): number[] {
    const found: Record<string, number> = {};
    this.index.terms.forEach((term, i) => {
      if (term.startsWith(token)) found[term] = i;
    });
    return Object.values(found);
  }

  private result(record: number): SearchResult {
    const page = this.index.pages[this.page[record]];
    const id = `${page.url}#${this.position[record]}`;
    const item = this.item[record];
    if (this.kind[record] === 1) {
      const [anchor, title] = page.headings[item];
      return { id, type: 'heading', url: `${page.url}#${anchor}`, title };
    }
    const [anchor, , table] = page.paragraphs[item];
    return {
      id,
      type: 'text',
      url: anchor ? `${page.url}#${anchor}` : page.url,
      page: this.page[record],
      paragraph: item,
      table: table === 1,
    };
  }

  search(query: string): SearchResult[] {
    const { count, average } = this.index;
    const scores = new Map<number, number>();
    for (const token of tokenize(query)) {
      const terms = this.matches(token);
      const own = this.termNumber.get(token);
      const ownFrequency = own === undefined ? undefined : this.termPostings(own).records.length;
      for (const term of terms) {
        const { records, counts } = this.termPostings(term);
        const termIdf = idf(records.length, count);
        const weight = term === own ? 1 : demotion(ownFrequency, records.length, count);
        for (let i = 0; i < records.length; i++) {
          const record = records[i];
          const tf = counts[i];
          // The same operations in the same order as the database, so the
          // scores and their ties are the same.
          const bm25 = (termIdf * (D + tf * (K + 1))) / (tf + K * (1 - B + (B * this.length[record]) / average));
          scores.set(record, (scores.get(record) ?? 0) + bm25 * weight);
        }
      }
    }
    const ranked = [...scores].sort((a, b) => (b[1] === a[1] ? a[0] - b[0] : b[1] - a[1]));

    // The first records of each page, with the pages in the order of their
    // best record.
    const groups = new Map<number, number[]>();
    for (const [record] of ranked) {
      const page = this.page[record];
      const group = groups.get(page);
      if (!group) groups.set(page, [record]);
      else if (group.length < PER_PAGE) group.push(record);
    }

    const list: SearchResult[] = [];
    for (const [p, records] of groups) {
      if (list.length >= LIMIT) break;
      const page = this.index.pages[p];
      list.push({ id: page.url, type: 'page', url: page.url, title: page.title, breadcrumbs: page.breadcrumbs });
      for (const record of records) {
        if (list.length >= LIMIT) break;
        if (this.kind[record] !== 0) list.push(this.result(record));
      }
    }
    return list;
  }
}
