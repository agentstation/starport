import { searchFiles } from '@/lib/docs-search-index';

// The build writes the docs search index to out/docs/search.json. The
// browser loads that file and searches it, so the site has no search
// server. The format and the engine are in src/lib/docs-search.ts.
export const revalidate = false;

export async function GET() {
  const { index } = await searchFiles();
  return Response.json(index);
}
