'use client';

import { Dialog } from '@base-ui/react/dialog';
import type { DefaultSearchDialogProps } from 'fumadocs-ui/components/dialog/search-default';
import { type SharedProps, SearchProvider } from 'fumadocs-ui/contexts/search';
import { type ReactNode, Suspense, lazy, useEffect, useState } from 'react';

// The build writes the search index as a static file, and the browser
// searches it. The site has no search server.
const SEARCH_OPTIONS: Partial<DefaultSearchDialogProps> = { type: 'static', api: '/docs/search.json' };

// The dialog and its search engine are most of the docs page script, and a
// reader who never searches needs neither. Until the first open, a bare
// dialog root holds the handle that the search buttons open; the first open
// (a button or the hot key) loads the real dialog. A pointer or focus on a
// search button starts the load early, so the dialog is often ready when
// the click lands.
const loadDialog = () => import('fumadocs-ui/components/dialog/search-default');
const DefaultSearchDialog = lazy(loadDialog);
const TRIGGERS = '[data-search], [data-search-full]';

function DeferredSearchDialog(props: SharedProps & Partial<DefaultSearchDialogProps>) {
  const { open, onOpenChange, dialogHandle } = props;
  const [wanted, setWanted] = useState(open);
  if (open && !wanted) setWanted(true);

  useEffect(() => {
    if (wanted) return;
    const intent = (event: Event) => {
      if (event.target instanceof Element && event.target.closest(TRIGGERS)) void loadDialog();
    };
    document.addEventListener('pointerover', intent);
    document.addEventListener('focusin', intent);
    return () => {
      document.removeEventListener('pointerover', intent);
      document.removeEventListener('focusin', intent);
    };
  }, [wanted]);

  const placeholder = <Dialog.Root open={open} onOpenChange={onOpenChange} handle={dialogHandle} />;
  if (!wanted) return placeholder;
  return (
    <Suspense fallback={placeholder}>
      <DefaultSearchDialog {...props} />
    </Suspense>
  );
}

// The search provider for the pages with a search button: the docs and the
// 404 page. The root layout leaves search off for the splash page.
export function SiteSearch({ children }: { children: ReactNode }) {
  return (
    <SearchProvider SearchDialog={DeferredSearchDialog} options={SEARCH_OPTIONS}>
      {children}
    </SearchProvider>
  );
}
