import { type BuildFacts, shortRevision } from '@/lib/build-facts';

// DocsPageFooter closes the article: the link to the page's source file on
// GitHub, then the quiet line of build facts. The facts sit here, not under
// the title, so the first paragraph follows the title at once. A reader who
// compares the build with an installed gateway finds them at the end of
// every page.
export function DocsPageFooter({ facts, editUrl }: { facts: BuildFacts; editUrl: string }) {
  return (
    <div className="not-prose mt-12 flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-t pt-4">
      <a
        href={editUrl}
        className="inline-flex min-h-11 items-center text-sm font-medium text-fd-muted-foreground underline-offset-4 transition-colors hover:text-fd-foreground hover:underline focus-visible:rounded-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-fd-ring"
      >
        Edit this page
      </a>
      <BuildFactsList facts={facts} />
    </div>
  );
}

// BuildFactsList names the same facts, in the same order and with the same
// labels, as the console page header. A list of terms takes no accessible
// name of its own, so the wrapper names the group.
function BuildFactsList({ facts }: { facts: BuildFacts }) {
  const entries: [string, string, string, string?][] = [
    ['Release', 'release', facts.release],
    ['Starmap', 'starmap', facts.starmap],
    ['Content', 'content', shortRevision(facts.contentRevision), facts.contentRevision],
  ];
  return (
    <div role="group" aria-label="Build information">
      <dl className="flex flex-wrap gap-x-4 gap-y-1 font-mono text-xs text-fd-muted-foreground">
        {entries.map(([label, key, value, title]) => (
          <div key={key} className="flex gap-1.5">
            <dt>{label}</dt>
            <dd data-fact={key} title={title} className="text-fd-foreground">
              {value}
            </dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
