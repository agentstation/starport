import type { Metadata } from 'next';
import Link from 'next/link';
import { SearchProvider } from 'fumadocs-ui/contexts/search';
import { HomeLayout } from 'fumadocs-ui/layouts/home';

import { SEARCH_OPTIONS, baseOptions } from '@/lib/layout.shared';

// The 404 page names itself, and search engines leave it out of the index.
// The host serves it at any missing path, so it has no URL of its own and
// gives no social card.
export const metadata: Metadata = {
  title: 'Page not found',
  robots: { index: false },
  openGraph: null,
  twitter: null,
};

// HomeLayout already renders the main landmark, so the message is a plain
// block inside it.
export default function NotFound() {
  return (
    <SearchProvider options={SEARCH_OPTIONS}>
      <HomeLayout {...baseOptions()}>
        <div className="mx-auto w-full max-w-4xl px-4 py-16">
          <h1 className="text-3xl font-semibold">Page not found</h1>
          <p className="mt-4 text-fd-muted-foreground">This address has no page.</p>
          <p className="mt-6 flex gap-4">
            <Link href="/" className="underline">
              Home
            </Link>
            <Link href="/docs" className="underline">
              Documentation
            </Link>
          </p>
        </div>
      </HomeLayout>
    </SearchProvider>
  );
}
