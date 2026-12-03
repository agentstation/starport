import { searchFiles } from '@/lib/docs-search-index';

// The build writes the paragraph text of each docs page to
// out/docs/search-text/<hash>.json. The search dialog loads a page's file
// only when the page is in the results.
export const revalidate = false;
export const dynamicParams = false;

export async function generateStaticParams() {
  const { texts } = await searchFiles();
  return [...texts.keys()].map((name) => ({ name: `${name}.json` }));
}

export async function GET(_request: Request, { params }: RouteContext<'/docs/search-text/[name]'>) {
  const { name } = await params;
  const { texts } = await searchFiles();
  const text = texts.get(name.replace(/\.json$/, ''));
  if (!text) return new Response(null, { status: 404 });
  return Response.json(text);
}
