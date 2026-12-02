import type { ComponentProps } from 'react';
import type { Metadata } from 'next';
import { notFound } from 'next/navigation';
import defaultMdxComponents from 'fumadocs-ui/mdx';
import { DocsBody, DocsDescription, DocsPage, DocsTitle } from 'fumadocs-ui/layouts/docs/page';

import { BuildFactsList } from '@/components/docs/build-facts';
import { buildFacts } from '@/lib/build-facts';
import { source } from '@/lib/source';

// A wide table scrolls sideways inside its wrapper. The wrapper is a named
// region in the tab order, so a keyboard reader can scroll it too (WCAG
// 2.1.1). The focus ring matches the code blocks.
function ScrollableTable(props: ComponentProps<'table'>) {
  return (
    <div
      role="region"
      tabIndex={0}
      aria-label="Table"
      className="relative overflow-auto prose-no-margin my-6 rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-fd-ring"
    >
      <table {...props} />
    </div>
  );
}

const mdxComponents = { ...defaultMdxComponents, table: ScrollableTable };

export default async function Page(props: PageProps<'/docs/[[...slug]]'>) {
  const params = await props.params;
  const page = source.getPage(params.slug);
  if (!page) notFound();

  const MDX = page.data.body;
  return (
    // DocsPage gives these props to its article, which holds the page
    // content. The article is the main landmark and the skip link target.
    <DocsPage toc={page.data.toc} role="main" tabIndex={-1}>
      <DocsTitle>{page.data.title}</DocsTitle>
      <DocsDescription className="mb-0">{page.data.description}</DocsDescription>
      <BuildFactsList facts={buildFacts()} />
      <DocsBody>
        {/* remarkDocsLinks already wrote every content link as a site URL. */}
        <MDX components={mdxComponents} />
      </DocsBody>
    </DocsPage>
  );
}

export function generateStaticParams() {
  return source.generateParams();
}

export async function generateMetadata(props: PageProps<'/docs/[[...slug]]'>): Promise<Metadata> {
  const params = await props.params;
  const page = source.getPage(params.slug);
  if (!page) notFound();

  const title = page.data.title;
  return {
    // The docs home title already names the site, so it skips the
    // "· Starport" suffix of the root title template.
    title: params.slug?.length || !title ? title : { absolute: title },
    description: page.data.description,
    alternates: { canonical: page.url },
  };
}
