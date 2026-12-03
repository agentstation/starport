import { SiteSearch } from '@/components/docs/site-search';

import './tokens.css';
import './hero.css';
import './journey.css';

// The splash page has its own night surface and its own type. Every rule in
// tokens.css, hero.css, and journey.css is scoped under `.splash`, so nothing
// leaks into the docs. The splash has no search button, but the search hot
// key opens the docs search here too. The index loads only when the dialog
// opens.
export default function Layout({ children }: LayoutProps<'/'>) {
  return (
    <SiteSearch>
      <div className="splash">{children}</div>
    </SiteSearch>
  );
}
