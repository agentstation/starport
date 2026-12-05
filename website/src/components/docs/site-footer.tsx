import Link from 'next/link';

import { GITHUB_URL, LICENSE_URL, RELEASES_URL } from '@/lib/layout.shared';

// The site footer of the docs and the 404 page: the way back to the splash
// page, the source, the releases, and the license. It is a direct child of
// the page body or of the docs grid, never of the article, so it is the
// contentinfo landmark. Each link is at least 44 px high (DESIGN.md, touch
// targets).
export function SiteFooter({ className = '' }: { className?: string }) {
  const link =
    'inline-flex min-h-11 items-center rounded-md px-2 text-fd-muted-foreground transition-colors hover:text-fd-foreground focus-visible:outline-2 focus-visible:outline-fd-ring';
  return (
    <footer className={`border-t text-sm ${className}`}>
      <div className="mx-auto flex w-full max-w-(--fd-layout-width,97rem) flex-wrap items-center justify-between gap-x-6 gap-y-2 px-4 py-4 md:px-6">
        <Link href="/" className={`${link} -ms-2 font-medium text-fd-foreground`}>
          Starport
        </Link>
        <nav aria-label="Site">
          <ul className="-me-2 flex flex-wrap items-center gap-x-2">
            <li>
              <a href={GITHUB_URL} className={link}>
                GitHub
              </a>
            </li>
            <li>
              <a href={RELEASES_URL} className={link}>
                Releases
              </a>
            </li>
            <li>
              <a href={LICENSE_URL} className={link}>
                License: AGPL-3.0
              </a>
            </li>
          </ul>
        </nav>
      </div>
    </footer>
  );
}
