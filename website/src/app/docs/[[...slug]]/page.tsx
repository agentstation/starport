import path from 'node:path';
import { Children, cloneElement, isValidElement, type ComponentProps, type ReactElement, type ReactNode } from 'react';
import type { Metadata } from 'next';
import { notFound } from 'next/navigation';
import defaultMdxComponents from 'fumadocs-ui/mdx';
import { CodeBlock, Pre } from 'fumadocs-ui/components/codeblock';
import { DocsBody, DocsDescription, DocsPage, DocsTitle } from 'fumadocs-ui/layouts/docs/page';

import { DocsPageFooter } from '@/components/docs/build-facts';
import { buildFacts } from '@/lib/build-facts';
import { GITHUB_URL } from '@/lib/layout.shared';
import { source } from '@/lib/source';
import { repoRoot } from '../../../../scripts/release-facts.mjs';

// The display name of each fence language in docs/site. A language outside
// the list shows its own name.
const LANGUAGE_NAMES: Record<string, string> = {
  bash: 'Shell',
  sh: 'Shell',
  shell: 'Shell',
  zsh: 'Shell',
  dotenv: 'Environment file',
  go: 'Go',
  json: 'JSON',
  powershell: 'PowerShell',
  python: 'Python',
  text: 'Text',
  toml: 'TOML',
  typescript: 'TypeScript',
  yaml: 'YAML',
};

// scripts/docsgen writes docs/site/generated/ from this Go file, which holds
// the prose and the table layout of both reference pages. A change to a
// generated page belongs there.
const GENERATED_DIR = 'docs/site/generated/';
const GENERATED_SOURCE = 'internal/config/reference_files.go';

// editUrl is the GitHub editor for the file that a docs page comes from.
function editUrl(absolutePath: string): string {
  const file = path.relative(repoRoot, absolutePath).split(path.sep).join('/');
  const target = file.startsWith(GENERATED_DIR) ? GENERATED_SOURCE : file;
  return `${GITHUB_URL}/edit/main/${target}`;
}

// textOf flattens a heading's children into its plain text.
function textOf(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(textOf).join('');
  if (isValidElement<{ children?: ReactNode }>(node)) return textOf(node.props.children);
  return '';
}

// languageOf reads the `language-*` class that the code highlighter puts on
// the code element inside a fenced block.
function languageOf(children: ReactNode): string | undefined {
  const code = Children.toArray(children).find(isValidElement) as ReactElement<{ className?: string }> | undefined;
  return code?.props.className?.match(/(?:^|\s)language-(\S+)/)?.[1];
}

// A break opportunity after each underscore and slash (either direction)
// lets a long setting name or path in a table cell wrap at a word boundary instead of widening
// its column past the article.
function withBreaks(text: string): ReactNode[] {
  return text.split(/(?<=[_/\\])/).flatMap((part, i) => (i === 0 ? [part] : [<wbr key={i} />, part]));
}

function TableCell(props: ComponentProps<'td'>) {
  const children = Children.map(props.children, (child) =>
    isValidElement<{ children?: ReactNode }>(child) && child.type === 'code' && typeof child.props.children === 'string'
      ? cloneElement(child, undefined, withBreaks(child.props.children))
      : child,
  );
  return <td {...props}>{children}</td>;
}

/*
 * pageComponents gives each code block and table a region name from the
 * nearest heading above it, so a screen reader's region list tells them
 * apart. MDX renders the page in document order, so each heading records
 * its text before the blocks under it render. A second block of the same
 * kind under one heading takes a number.
 */
function pageComponents(title: string) {
  let heading = title;
  const used = new Map<string, number>();
  const regionName = (kind: string) => {
    const name = `${kind}: ${heading}`;
    const count = (used.get(name) ?? 0) + 1;
    used.set(name, count);
    return count === 1 ? name : `${name} (${count})`;
  };
  const DefaultH2 = defaultMdxComponents.h2;
  const DefaultH3 = defaultMdxComponents.h3;

  return {
    ...defaultMdxComponents,
    h2(props: ComponentProps<'h2'>) {
      heading = textOf(props.children);
      return <DefaultH2 {...props} />;
    },
    h3(props: ComponentProps<'h3'>) {
      heading = textOf(props.children);
      return <DefaultH3 {...props} />;
    },
    // A fenced block shows its file name (the `title` meta) or its language
    // in a header bar beside the copy button. The scroller is a named
    // region in the tab order, so a keyboard reader can scroll it.
    pre({ title, children, ...props }: ComponentProps<'pre'> & { icon?: string }) {
      const language = languageOf(children);
      const label = title ?? (language ? (LANGUAGE_NAMES[language] ?? language) : 'Code');
      return (
        <CodeBlock
          {...props}
          title={label}
          data-code-block=""
          viewportProps={{ 'aria-label': regionName(`${title ?? label} code`) }}
        >
          <Pre>{children}</Pre>
        </CodeBlock>
      );
    },
    // A wide table scrolls sideways inside its wrapper. The wrapper is a
    // named region in the tab order, so a keyboard reader can scroll it too
    // (WCAG 2.1.1). The focus ring matches the code blocks. `data-wide`
    // lets the table use the full article width past the text measure.
    table(props: ComponentProps<'table'>) {
      return (
        <div
          role="region"
          tabIndex={0}
          aria-label={regionName('Table')}
          data-wide=""
          className="relative overflow-auto prose-no-margin my-6 rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-fd-ring"
        >
          <table {...props} />
        </div>
      );
    },
    // A Markdown table has one header row, so each header cell names its
    // column. The scope lets a screen reader tie a body cell to it.
    th(props: ComponentProps<'th'>) {
      return <th scope="col" {...props} />;
    },
    td: TableCell,
  };
}

// The "On this page" bar is a Base UI Collapsible root, which takes a
// `render` element. Fumadocs types the container prop as div attributes,
// so the cast names the one Base UI prop that it leaves out.
const TOC_POPOVER_CONTAINER = { 'aria-label': 'On this page', render: <nav /> } as ComponentProps<'div'>;

export default async function Page(props: PageProps<'/docs/[[...slug]]'>) {
  const params = await props.params;
  const page = source.getPage(params.slug);
  if (!page) notFound();
  if (!page.absolutePath) throw new Error(`docs page ${page.path} has no source file path`);

  const MDX = page.data.body;
  return (
    // DocsPage gives these props to its article, which holds the page
    // content. The article is the main landmark and the skip link target.
    // Below the desktop width, the "On this page" bar renders as a nav
    // element. Its `header` then is not a second banner beside the site
    // header. An ARIA role on a div does not scope a header.
    <DocsPage
      toc={page.data.toc}
      tableOfContentPopover={{ container: TOC_POPOVER_CONTAINER }}
      role="main"
      tabIndex={-1}
    >
      <DocsTitle className="text-[1.875rem] leading-[2.25rem]">{page.data.title}</DocsTitle>
      {/* On a phone the description takes the body size, so a long one
          does not push the first paragraph far below the title. */}
      <DocsDescription className="mb-4 text-base leading-[1.625rem] md:mb-8 md:text-lg md:leading-7">
        {page.data.description}
      </DocsDescription>
      <DocsBody>
        {/* remarkDocsLinks already wrote every content link as a site URL. */}
        <MDX components={pageComponents(page.data.title ?? page.url)} />
      </DocsBody>
      <DocsPageFooter facts={buildFacts()} editUrl={editUrl(page.absolutePath)} />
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

  return {
    // Every docs page, the docs home too, takes the "· Starport" suffix of
    // the root title template, so a tab or a shared card names the site.
    title: page.data.title,
    description: page.data.description,
    alternates: { canonical: page.url },
  };
}
