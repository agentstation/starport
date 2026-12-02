import { SearchProvider } from 'fumadocs-ui/contexts/search';
import { DocsLayout } from 'fumadocs-ui/layouts/docs';

import { SEARCH_OPTIONS, baseOptions } from '@/lib/layout.shared';
import { source } from '@/lib/source';

export default function Layout({ children }: LayoutProps<'/docs'>) {
  return (
    <SearchProvider options={SEARCH_OPTIONS}>
      {/* The first stop in the tab order jumps past the navigation to the
          page article (#nd-page), which is the main landmark (WCAG 2.4.1). */}
      <a
        href="#nd-page"
        className="sr-only focus:not-sr-only focus:fixed focus:start-4 focus:top-4 focus:z-50 focus:rounded-md focus:bg-fd-background focus:px-4 focus:py-2 focus:text-sm focus:font-medium focus:text-fd-foreground focus:outline-2 focus:outline-fd-ring"
      >
        Skip to content
      </a>
      {/* The sidebar lists every page. Its links do not prefetch on view:
          a page would otherwise fetch the route data of each sibling page it
          shows. A link still loads its page on click. */}
      <DocsLayout tree={source.getPageTree()} {...baseOptions()} sidebar={{ prefetch: false }}>
        {children}
      </DocsLayout>
    </SearchProvider>
  );
}
