import Image from 'next/image';
import type { SVGProps } from 'react';
import type { BaseLayoutProps } from 'fumadocs-ui/layouts/shared';

export const GITHUB_URL = 'https://github.com/agentstation/starport';
export const RELEASES_URL = `${GITHUB_URL}/releases`;
export const LICENSE_URL = `${GITHUB_URL}/blob/main/LICENSE`;

// SITE_URL is the public origin. The metadata, the sitemap, and robots.txt
// make their absolute URLs from it.
export const SITE_URL = 'https://starport.agentstation.ai';

// The GitHub mark. It is decoration inside a link that has its own name, so
// screen readers skip it.
export function GitHubIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false" {...props}>
      <path d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12" />
    </svg>
  );
}

// The docs layout options. The sidebar lists the page tree, whose root page
// is "Documentation", so the layout adds no link of its own to /docs. The
// GitHub link is an icon item with a name; the Fumadocs `githubUrl` icon is
// an unnamed `svg role="img"`.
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
    links: [
      {
        type: 'icon',
        url: GITHUB_URL,
        text: 'GitHub',
        label: 'GitHub',
        icon: <GitHubIcon />,
        external: true,
      },
    ],
  };
}
