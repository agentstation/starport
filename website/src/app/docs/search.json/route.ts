import { createFromSource } from 'fumadocs-core/search/server';

import { source } from '@/lib/source';

// The build writes the search index to out/docs/search.json. The browser
// loads that file and searches it, so the site has no search server.
//
// The search dialog ranks hits by relevance and never sorts them by a
// field, so the index leaves out the sort tables. They were the largest
// part of the file (about 1.1 MB of 4.1 MB).
//
// The dialog matches the query against the content alone and groups the
// hits by page, so the index indexes those two fields alone. The default
// schema also indexes the url, type, breadcrumbs, tags, locale, and
// embeddings, which the dialog never searches or filters on (the site has
// no tags, one locale, and no embeddings). Each document still stores every
// field, and the dialog reads the url, type, and breadcrumbs from it.
// Fumadocs passes its options to the database after its own schema, so
// the schema here replaces the default one. The option types leave the
// schema out, so the options are a variable and not an object literal.
const options = {
  language: 'english',
  sort: { enabled: false },
  schema: { content: 'string', page_id: 'string' },
} as const;

export const revalidate = false;
export const { staticGET: GET } = createFromSource(source, options);
