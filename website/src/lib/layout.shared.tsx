import Image from 'next/image';
import type { DefaultSearchDialogProps } from 'fumadocs-ui/components/dialog/search-default';
import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';

export const GITHUB_URL = 'https://github.com/agentstation/starport';

// SITE_URL is the public origin. The metadata, the sitemap, and robots.txt
// make their absolute URLs from it.
export const SITE_URL = 'https://starport.agentstation.ai';

// The build writes the search index as a static file, and the browser
// searches it. The site has no search server. Only the pages with a search
// button (the docs and the 404 page) mount the search provider, because the
// provider loads the search dialog and its engine as soon as it mounts.
export const SEARCH_OPTIONS: Partial<DefaultSearchDialogProps> = { type: 'static', api: '/docs/search.json' };

export function baseOptions(): BaseLayoutProps {
  return {
    nav: {
      title: (
        <>
          {/* The mark is decoration beside the name, so it has empty alt text. */}
          <Image src="/favicon.svg" alt="" width={20} height={20} />
          <span className="font-semibold">Starport</span>
        </>
      ),
      url: '/',
    },
    githubUrl: GITHUB_URL,
    links: [{ text: 'Documentation', url: '/docs', active: 'nested-url' }],
  };
}
