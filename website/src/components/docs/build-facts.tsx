import { type BuildFacts, shortRevision } from '@/lib/build-facts';

// BuildFactsList is the quiet line of build facts under the page title. It
// names the same facts, in the same order and with the same labels, as the
// console page header. A list of terms takes no accessible name of its own,
// so the wrapper names the group.
export function BuildFactsList({ facts }: { facts: BuildFacts }) {
  const entries: [string, string, string, string?][] = [
    ['Release', 'release', facts.release],
    ['Starmap', 'starmap', facts.starmap],
    ['Content', 'content', shortRevision(facts.contentRevision), facts.contentRevision],
  ];
  return (
    <div role="group" aria-label="Build information" className="not-prose mb-8">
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
