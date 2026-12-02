'use client';

import { Dialog } from '@base-ui/react/dialog';
import { buttonVariants } from 'fumadocs-ui/components/ui/button';
import { type SharedProps, SearchProvider } from 'fumadocs-ui/contexts/search';
import { useRouter } from 'next/navigation';
import {
  type KeyboardEvent,
  type ReactNode,
  type SVGProps,
  Fragment,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react';

import { DocsSearch, SEARCH_INDEX_URL, type SearchIndex, type SearchText, searchTextUrl } from '@/lib/docs-search';
import { type SearchOutcome, searchKey, searchPick, searchView } from '@/lib/docs-search-view';

// The search dialog. It is part of the page script, so a click or the hot
// key shows it and focuses its input at once. The reader can type while the
// index loads; the dialog searches the text in the input when the index is
// ready. The index loads on the first open, or earlier when a pointer or the
// focus reaches a search button. The text of a page loads only when the page
// is in the results. Fumadocs gives the look: the classes follow its
// default dialog.

// Fumadocs waits this long after a keystroke before it searches.
const DELAY_MS = 100;
const TRIGGERS = '[data-search], [data-search-full]';

async function fetchJson<T>(url: string): Promise<T> {
  const response = await fetch(url);
  if (!response.ok) throw new Error(`${url}: ${response.status}`);
  return (await response.json()) as T;
}

// One load for the page session. A failed load is forgotten, so the next
// search tries again.
function once<T>(load: () => Promise<T>): () => Promise<T> {
  let pending: Promise<T> | undefined;
  return () => {
    pending ??= load().catch((error: unknown) => {
      pending = undefined;
      throw error;
    });
    return pending;
  };
}

const loadEngine = once(async () => new DocsSearch(await fetchJson<SearchIndex>(SEARCH_INDEX_URL)));
const textLoads = new Map<string, () => Promise<SearchText>>();
function loadText(name: string): Promise<SearchText> {
  let load = textLoads.get(name);
  if (!load) textLoads.set(name, (load = once(() => fetchJson<SearchText>(searchTextUrl(name)))));
  return load();
}

interface Item {
  id: string;
  type: 'page' | 'heading' | 'text';
  url: string;
  content: string;
  breadcrumbs?: string[];
  table?: boolean;
}

async function find(query: string): Promise<Item[]> {
  const engine = await loadEngine();
  const results = engine.search(query);
  const names = new Set<string>();
  for (const result of results) if (result.type === 'text') names.add(engine.index.pages[result.page].text);
  const texts = new Map(await Promise.all([...names].map(async (name) => [name, await loadText(name)] as const)));
  return results.map((result): Item => {
    if (result.type !== 'text') return { ...result, content: result.title };
    const text = texts.get(engine.index.pages[result.page].text)!;
    return { id: result.id, type: 'text', url: result.url, content: text[result.paragraph], table: result.table };
  });
}

function SiteSearchDialog({ open, onOpenChange, dialogHandle }: SharedProps) {
  const router = useRouter();
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listId = useId();
  const [query, setQuery] = useState('');
  const [outcome, setOutcome] = useState<SearchOutcome<Item>>();
  const [activeId, setActiveId] = useState<string>();

  // A pointer or the focus on a search button starts the index load.
  useEffect(() => {
    const intent = (event: Event) => {
      if (event.target instanceof Element && event.target.closest(TRIGGERS)) void loadEngine().catch(() => {});
    };
    document.addEventListener('pointerover', intent);
    document.addEventListener('focusin', intent);
    return () => {
      document.removeEventListener('pointerover', intent);
      document.removeEventListener('focusin', intent);
    };
  }, []);

  useEffect(() => {
    if (open) void loadEngine().catch(() => {});
  }, [open]);

  const searching = query.trim() !== '';
  useEffect(() => {
    if (!open || !searching) return;
    let live = true;
    const timer = setTimeout(() => {
      find(query).then(
        (items) => {
          if (!live) return;
          setOutcome({ query, items });
          setActiveId(undefined);
        },
        () => live && setOutcome({ query, failed: true }),
      );
    }, DELAY_MS);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [open, query, searching]);

  // New results start at the top of the list, where their first result is
  // active.
  useEffect(() => {
    if (listRef.current) listRef.current.scrollTop = 0;
  }, [outcome]);

  const view = searchView(query, outcome, activeId);
  const { loading, items, failed, active, status } = view;
  const optionId = (item: Item) => `${listId}-${items!.indexOf(item)}`;

  const select = (item: Item) => {
    router.push(item.url);
    onOpenChange(false);
  };

  // While a search runs, the list shows the results of the earlier text and
  // the keys do nothing: Enter must not open a result for that text.
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    const action = searchKey(view, event.key);
    if (!action) return;
    if ('move' in action) {
      setActiveId(action.move.id);
      document.getElementById(optionId(action.move))?.scrollIntoView({ block: 'nearest' });
    } else {
      select(action.open);
    }
    event.preventDefault();
  };

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange} handle={dialogHandle}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-fd-overlay backdrop-blur-xs data-open:animate-fd-fade-in data-closed:animate-fd-fade-out motion-reduce:data-open:animate-none motion-reduce:data-closed:animate-none" />
        <Dialog.Popup
          initialFocus={(interaction) => {
            // On touch, the focus moves without a scroll, as in Fumadocs.
            if (interaction === 'touch') {
              inputRef.current?.focus({ preventScroll: true });
              return false;
            }
            return inputRef.current;
          }}
          className="fixed top-4 left-1/2 z-50 flex max-h-[calc(100%-2rem)] w-[calc(100%-1rem)] max-w-screen-sm -translate-x-1/2 flex-col overflow-hidden rounded-xl border bg-fd-popover text-fd-popover-foreground shadow-2xl focus-visible:outline-none data-open:animate-fd-dialog-in data-closed:animate-fd-dialog-out motion-reduce:data-open:animate-none motion-reduce:data-closed:animate-none md:top-[max(1rem,calc(50%-250px))] md:max-h-[calc(100%-max(1rem,calc(50%-250px))-1rem)]"
        >
          <Dialog.Title className="sr-only">Search</Dialog.Title>
          <div className="flex shrink-0 flex-row items-center gap-2 p-3">
            <SearchIcon
              className={`size-5 shrink-0 text-fd-muted-foreground ${loading ? 'animate-pulse duration-400 motion-reduce:animate-none' : ''}`}
            />
            <input
              ref={inputRef}
              type="search"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              onKeyDown={onKeyDown}
              placeholder="Search"
              aria-label="Search the docs"
              role="combobox"
              aria-autocomplete="list"
              aria-expanded={items !== undefined && items.length > 0}
              aria-controls={listId}
              aria-activedescendant={active ? optionId(active) : undefined}
              autoComplete="off"
              spellCheck={false}
              className="w-0 flex-1 bg-transparent text-lg placeholder:text-fd-muted-foreground focus-visible:outline-none [&::-webkit-search-cancel-button]:hidden"
            />
            {loading ? (
              // The status line is for screen readers. This label shows the
              // same state on screen, in both motion settings, when a search
              // takes longer than 300 ms, so a fast search does not flash it.
              <span
                aria-hidden="true"
                className="shrink-0 text-sm text-fd-muted-foreground transition-[visibility] delay-300 duration-0 starting:invisible"
              >
                Searching…
              </span>
            ) : null}
            <button
              type="button"
              aria-label="Close Search"
              onClick={() => onOpenChange(false)}
              className={buttonVariants({ color: 'outline', size: 'sm', className: 'font-mono text-fd-muted-foreground' })}
            >
              ESC
            </button>
          </div>
          <div role="status" className="sr-only">
            {status}
          </div>
          {failed ? (
            <p className="shrink-0 border-t py-12 text-center text-sm text-fd-muted-foreground">Search is not available. Try again.</p>
          ) : null}
          {items ? (
            <div
              ref={listRef}
              id={listId}
              role="listbox"
              aria-label="Results"
              aria-busy={loading}
              className="flex max-h-[460px] min-h-0 w-full flex-col overflow-y-auto border-t p-1"
            >
              {items.length === 0 ? (
                <p role="presentation" className="py-12 text-center text-sm text-fd-muted-foreground">
                  No results found
                </p>
              ) : null}
              {items.map((item, index) => (
                <div
                  key={item.id}
                  id={`${listId}-${index}`}
                  role="option"
                  aria-selected={item === active}
                  aria-disabled={loading || undefined}
                  onPointerMove={() => {
                    if (searchPick(view, item)) setActiveId(item.id);
                  }}
                  onClick={() => {
                    const picked = searchPick(view, item);
                    if (picked) select(picked);
                  }}
                  className={`group relative shrink-0 overflow-hidden ${loading ? 'cursor-progress' : 'cursor-pointer'} rounded-lg px-2.5 py-2 text-start text-sm select-none ${item === active ? 'bg-fd-accent text-fd-accent-foreground' : ''}`}
                >
                  <ItemBody item={item} />
                </div>
              ))}
            </div>
          ) : null}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function ItemBody({ item }: { item: Item }) {
  return (
    <>
      {item.breadcrumbs && item.breadcrumbs.length > 0 ? (
        <div className="inline-flex items-center text-xs text-fd-muted-foreground group-aria-selected:text-fd-accent-foreground/80">
          {item.breadcrumbs.map((crumb, i) => (
            <Fragment key={i}>
              {i > 0 ? <ChevronIcon className="size-4" /> : null}
              {crumb}
            </Fragment>
          ))}
        </div>
      ) : null}
      {item.type !== 'page' ? <div role="none" className="absolute inset-y-0 start-3 w-px bg-fd-border" /> : null}
      {item.type === 'heading' ? <HashIcon className="absolute start-6 top-2.5 size-4 text-fd-muted-foreground" /> : null}
      <div
        className={
          item.type === 'text' ? 'min-w-0 ps-4 text-fd-popover-foreground/80 [overflow-wrap:anywhere]' : `min-w-0 font-medium ${item.type === 'heading' ? 'ps-8' : ''}`
        }
      >
        {item.type === 'text' ? <Snippet text={item.content} table={item.table} /> : item.content}
      </div>
    </>
  );
}

// The record text is Markdown. The dialog shows its code spans and strong
// text, and a table as its body rows, one line each.
function Snippet({ text, table }: { text: string; table?: boolean }) {
  if (!table) return <Inline text={text} />;
  const rows = text
    .split('\n')
    .filter((line) => !/^\|?[\s:|-]+\|?$/.test(line))
    .slice(1)
    .map((line) =>
      line
        .replace(/^\||\|$/g, '')
        .split('|')
        .map((cell) => cell.trim())
        .join(' · '),
    );
  return (
    <>
      {rows.map((row, i) => (
        <p key={i}>
          <Inline text={row} />
        </p>
      ))}
    </>
  );
}

function Inline({ text }: { text: string }) {
  return text.split(/(`[^`]+`)/).map((part, i) => {
    if (part.startsWith('`') && part.endsWith('`') && part.length > 1) {
      return (
        <code key={i} className="rounded-md border bg-fd-secondary px-px text-fd-secondary-foreground">
          {part.slice(1, -1)}
        </code>
      );
    }
    return part.split(/\*\*(.+?)\*\*/).map((piece, j) =>
      j % 2 === 1 ? (
        <strong key={`${i}-${j}`} className="font-medium text-fd-accent-foreground">
          {piece}
        </strong>
      ) : (
        <Fragment key={`${i}-${j}`}>{piece}</Fragment>
      ),
    );
  });
}

function Icon({ children, ...props }: SVGProps<SVGSVGElement>) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...props}
    >
      {children}
    </svg>
  );
}

function SearchIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <Icon {...props}>
      <circle cx="11" cy="11" r="8" />
      <path d="m21 21-4.3-4.3" />
    </Icon>
  );
}

function ChevronIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <Icon {...props}>
      <path d="m9 18 6-6-6-6" />
    </Icon>
  );
}

function HashIcon(props: SVGProps<SVGSVGElement>) {
  return (
    <Icon {...props}>
      <path d="M4 9h16M4 15h16M10 3 8 21M16 3l-2 18" />
    </Icon>
  );
}

// The search provider for every page: the splash page, the docs, and the 404
// page. The docs and the 404 page show a search button. The splash page has
// only the hot key, and it loads the index only when the dialog opens.
export function SiteSearch({ children }: { children: ReactNode }) {
  return <SearchProvider SearchDialog={SiteSearchDialog}>{children}</SearchProvider>;
}
