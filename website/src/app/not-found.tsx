import type { Metadata } from 'next';
import Image from 'next/image';
import Link from 'next/link';
import { FullSearchTrigger } from 'fumadocs-ui/layouts/shared/slots/search-trigger';

import { SiteFooter } from '@/components/docs/site-footer';
import { SiteSearch } from '@/components/docs/site-search';
import { AREAS, DOCS_BASE } from '@/lib/docs-routes';

// The 404 page names itself, and search engines leave it out of the index.
// The host serves it at any missing path, so it has no URL of its own and
// gives no social card.
export const metadata: Metadata = {
  title: 'Page not found',
  robots: { index: false },
  openGraph: null,
  twitter: null,
};

// The page offers the two ways on from a missing address: search, and the
// documentation sections in reading order. It has no layout header: the
// Fumadocs home header puts links and blocks directly in a list, which is
// not a valid list (axe `list`).
export default function NotFound() {
  return (
    <SiteSearch>
      <main className="flex flex-1 flex-col items-center px-4 py-16 md:py-24">
        <div className="flex w-full max-w-xl flex-col items-center text-center">
          <Link
            href="/"
            className="inline-flex min-h-11 items-center gap-2.5 rounded-md px-2 font-semibold focus-visible:outline-2 focus-visible:outline-fd-ring"
          >
            {/* The mark is decoration beside the name, so it has empty alt text. */}
            <Image src="/favicon.svg" alt="" width={28} height={28} />
            Starport
          </Link>
          <p className="mt-10 font-mono text-sm text-fd-muted-foreground">404</p>
          <h1 className="mt-2 text-3xl font-semibold tracking-tight">Page not found</h1>
          <p className="mt-4 text-fd-muted-foreground">This address has no page. Search the docs, or start from a section.</p>
          <FullSearchTrigger className="mt-8 h-11 w-full max-w-md rounded-lg ps-3 pe-2" />
        </div>
        <nav aria-labelledby="not-found-sections" className="mt-14 w-full max-w-xl">
          <h2 id="not-found-sections" className="px-2 text-sm font-medium text-fd-muted-foreground">
            Documentation sections
          </h2>
          <ul className="mt-2 grid border-t sm:grid-cols-2 sm:gap-x-6">
            <li className="border-b">
              <Link
                href={DOCS_BASE}
                className="flex min-h-11 items-center rounded-md px-2 font-medium transition-colors hover:text-fd-primary focus-visible:outline-2 focus-visible:outline-fd-ring"
              >
                Documentation
              </Link>
            </li>
            {AREAS.map((area) => (
              <li key={area.slug} className="border-b">
                <Link
                  href={`${DOCS_BASE}/${area.slug}`}
                  className="flex min-h-11 items-center rounded-md px-2 transition-colors hover:text-fd-primary focus-visible:outline-2 focus-visible:outline-fd-ring"
                >
                  {area.title}
                </Link>
              </li>
            ))}
          </ul>
        </nav>
      </main>
      <SiteFooter />
    </SiteSearch>
  );
}
