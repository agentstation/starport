import { createFromSource } from 'fumadocs-core/search/server';

import { source } from '@/lib/source';

// The build writes the search index to out/docs/search.json. The browser
// loads that file and searches it, so the site has no search server.
//
// The search dialog ranks hits by relevance and never sorts them by a
// field, so the index leaves out the sort tables. They were the largest
// part of the file (about 1.1 MB of 4.1 MB).
export const revalidate = false;
export const { staticGET: GET } = createFromSource(source, { language: 'english', sort: { enabled: false } });
