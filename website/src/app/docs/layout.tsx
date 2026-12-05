import { DocsLayout } from 'fumadocs-ui/layouts/docs';

import { DrawerEscape } from '@/components/docs/drawer-escape';
import { SiteFooter } from '@/components/docs/site-footer';
import { SiteSearch } from '@/components/docs/site-search';
import { baseOptions } from '@/lib/layout.shared';
import { source } from '@/lib/source';

export default function Layout({ children }: LayoutProps<'/docs'>) {
  return (
    <SiteSearch>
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
        <DrawerEscape />
        {children}
        {/* The footer takes the row below the main area of the layout grid,
            in the main column alone. The sidebar and the table of contents
            are sticky and as high as the viewport, so each one covers its
            own column of that row. The row is explicit: on wide screens the
            header cell above the main area is empty, and auto-placement
            would put the footer there. */}
        <SiteFooter className="[grid-row-start:main-end] [grid-column:main]" />
      </DocsLayout>
    </SiteSearch>
  );
}
