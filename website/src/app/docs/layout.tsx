import { DocsLayout } from 'fumadocs-ui/layouts/docs';

import { baseOptions } from '@/lib/layout.shared';
import { source } from '@/lib/source';

export default function Layout({ children }: LayoutProps<'/docs'>) {
  return (
    <>
      {/* The first stop in the tab order jumps past the navigation to the
          page article (#nd-page), which is the main landmark (WCAG 2.4.1). */}
      <a
        href="#nd-page"
        className="sr-only focus:not-sr-only focus:fixed focus:start-4 focus:top-4 focus:z-50 focus:rounded-md focus:bg-fd-background focus:px-4 focus:py-2 focus:text-sm focus:font-medium focus:text-fd-foreground focus:outline-2 focus:outline-fd-ring"
      >
        Skip to content
      </a>
      <DocsLayout tree={source.getPageTree()} {...baseOptions()}>
        {children}
      </DocsLayout>
    </>
  );
}
