import { useQuery } from "@tanstack/react-query";
import { Link, useRouterState } from "@tanstack/react-router";
import {
  BarChart3,
  BookOpen,
  Building2,
  ExternalLink as NewTabIcon,
  FileText,
  Film,
  Key,
  LayoutDashboard,
  MessageSquare,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  ScrollText,
  Search as SearchIcon,
  Server,
  Settings,
  ShieldAlert,
  ScanText,
  SlidersHorizontal,
  Sparkles,
  Sun,
  UserRound,
  Users,
  UsersRound,
} from "lucide-react";
import {
  Suspense,
  lazy,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";

import { CommandPalette, openCommandPalette } from "@/components/palette/CommandPalette";
import { CatalogIndicator } from "@/components/shell/CatalogPanel";
import { TitleActionsTarget } from "@/components/shell/TitleActions";
import { GitHubMark } from "@/components/ui/icons";
import { Toaster } from "@/components/ui/sonner";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { buildLabel } from "@/lib/api";
import { queries } from "@/lib/queries";
import { appliedTheme, onThemeChange, setTheme } from "@/lib/theme";
import { useShellTier } from "@/lib/useMediaQuery";
import { cn } from "@/lib/utils";

// The small-screen top bar carries the sheet machinery, which a desktop
// first paint does not need.
const SmallScreenNav = lazy(() => import("@/components/shell/SmallScreenNav"));

// Nav is grouped by who reaches for it (DESIGN.md information
// architecture): the catalog everyone browses, the account surface a
// caller owns, and the gateway surface an operator runs. A local
// developer is all three at once, so nothing hides — the labels only
// say which hat a page belongs to. A fullPage item leaves the client
// router: the gateway serves the documentation as static pages.
export const NAV_SECTIONS: ReadonlyArray<{
  label: string | null;
  items: ReadonlyArray<{ to: string; label: string; icon: typeof LayoutDashboard; fullPage?: boolean }>;
}> = [
  {
    label: null,
    items: [
      { to: "/", label: "Overview", icon: LayoutDashboard },
      { to: "/chat", label: "Chat", icon: MessageSquare },
    ],
  },
  {
    label: "Catalog",
    items: [
      { to: "/models", label: "Models", icon: Sparkles },
      { to: "/providers", label: "Providers", icon: Server },
      { to: "/authors", label: "Authors", icon: Users },
    ],
  },
  {
    label: "Account",
    items: [
      { to: "/keys", label: "API keys", icon: Key },
      { to: "/files", label: "Files", icon: FileText },
      { to: "/jobs", label: "Jobs", icon: Film },
      { to: "/documents", label: "Documents", icon: ScanText },
      { to: "/presets", label: "Presets", icon: SlidersHorizontal },
      { to: "/usage", label: "Usage", icon: BarChart3 },
    ],
  },
  {
    label: "Gateway",
    items: [
      { to: "/accounts", label: "Accounts", icon: Building2 },
      { to: "/members", label: "Members", icon: UserRound },
      { to: "/teams", label: "Teams", icon: UsersRound },
      { to: "/audit", label: "Audit log", icon: ScrollText },
      { to: "/settings", label: "Settings", icon: Settings },
    ],
  },
  {
    label: null,
    items: [{ to: "/docs/", label: "Docs", icon: BookOpen, fullPage: true }],
  },
];

const COLLAPSE_KEY = "starport.sidebar.collapsed";
// SIDEBAR_ID is the target the collapse toggle names through aria-controls,
// so assistive technology can tie the button to the rail it resizes.
const SIDEBAR_ID = "console-sidebar";

function useGatewayHealth() {
  return useQuery(queries.health());
}

function StarMark() {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" className="size-5 text-accent">
      <path
        fill="currentColor"
        d="M12 1l2.4 7.2L22 10l-7.6 1.8L12 19l-2.4-7.2L2 10l7.6-1.8z"
      />
    </svg>
  );
}

// FOOTER_ITEM matches the nav-item geometry exactly (h-9, px-3,
// gap-2.5, 16px icons), so the collapsed rail reads as one aligned
// icon column from top to bottom. In the phone sheet a footer item takes
// the nav row's 44 px height, as a nav item does.
const FOOTER_ITEM =
  "flex h-9 items-center gap-2.5 rounded-sm px-3 text-base text-text-3 transition-colors duration-150 ease-standard hover:bg-bg-hover hover:text-text-2";

// The toggle names the state the console is in — the icon and label
// both read as "this is the current theme" — and clicking it flips to
// the other one. Showing the target instead reads as a wrong status.
function ThemeToggle({ collapsed, inSheet }: { collapsed: boolean; inSheet: boolean }) {
  const theme = useSyncExternalStore(onThemeChange, appliedTheme);
  const flip = () => {
    setTheme(theme === "dark" ? "light" : "dark");
  };
  const Icon = theme === "dark" ? Moon : Sun;
  const label = theme === "dark" ? "Dark theme" : "Light theme";
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            onClick={flip}
            aria-label={theme === "dark" ? "Dark theme — switch to light" : "Light theme — switch to dark"}
            className={cn(FOOTER_ITEM, inSheet && "h-11", collapsed && "justify-center px-0")}
          />
        }
      >
        <Icon className="size-4 shrink-0" />
        {!collapsed && <span>{label}</span>}
      </TooltipTrigger>
      <TooltipContent side="right">
        {theme === "dark" ? "Switch to light theme" : "Switch to dark theme"}
      </TooltipContent>
    </Tooltip>
  );
}

function GatewayStatus({ collapsed }: { collapsed: boolean }) {
  const health = useGatewayHealth();
  const ok = health.data?.status === "ok";
  const label = health.isPending ? "Connecting" : ok ? "Gateway healthy" : "Gateway unreachable";
  const version = ok ? buildLabel(health.data?.version) : undefined;
  // The version takes a line of its own under the status, so neither one is
  // cut off at the width of the rail.
  return (
    <div
      className={cn("flex min-h-9 items-center gap-2.5 px-3 py-1", collapsed && "justify-center px-0")}
      title={version ? `${label} · ${version}` : label}
    >
      {/* The dot sits inside an icon-sized box so it lines up with the
          16px icons above and below it. */}
      <span className="flex size-4 shrink-0 items-center justify-center">
        <span
          aria-hidden="true"
          className={cn(
            "size-2 rounded-full",
            health.isPending ? "bg-text-4" : ok ? "bg-success" : "bg-error",
          )}
        />
      </span>
      {!collapsed && (
        <span className="flex min-w-0 flex-col text-base leading-tight text-text-3">
          <span>{label}</span>
          {version ? <span className="text-xs">{version}</span> : null}
        </span>
      )}
    </div>
  );
}

// OpenGatewayBanner states the one gateway setting a person cannot infer from
// the screen in front of them. With authentication off, every page looks
// exactly as it does with a key — which is how an operator leaves a gateway
// open and never notices. It rides above the content on every route rather
// than living only in Settings, because the mistake is made everywhere else.
function useOpenGateway(): boolean {
  const { data } = useQuery({
    ...queries.authMode(),
  });
  return data?.mode === "disabled";
}

// BANNER_HEIGHT is stated once and consumed twice: the strip is exactly this
// tall, and the chat route sizes its full-height column against it. A route
// that assumes the whole viewport would otherwise overflow by the strip.
const BANNER_HEIGHT = "2.25rem";

function OpenGatewayBanner() {
  return (
    <div
      role="status"
      data-testid="auth-mode-banner"
      className="flex h-9 items-center gap-2 border-b border-border-1 bg-warning-tint px-4 text-sm text-text-1 md:px-8"
    >
      <ShieldAlert aria-hidden="true" className="size-4 shrink-0 text-warning" />
      <span>
        Authentication is off. This gateway answers every request that reaches
        it, with no API key.
      </span>
      <Link
        to="/settings"
        className="ml-auto shrink-0 text-accent-link transition-colors duration-150 ease-standard hover:underline"
      >
        Require a key
      </Link>
    </div>
  );
}

// SidebarBody is the navigation column's content. The desktop aside and
// the small-screen sheet render the same body, so one list of destinations
// serves both. Inside the sheet a tap on a link closes it, the rows grow
// to a touch target, and the collapse control and the keyboard hint go
// away because neither applies.
function SidebarBody({
  collapsed,
  inSheet,
  onCollapse,
  onNavigate,
}: {
  collapsed: boolean;
  inSheet: boolean;
  onCollapse: () => void;
  onNavigate?: () => void;
}) {
  const rowHeight = inSheet ? "h-11" : "h-9";
  return (
    <>
      <div className={cn("flex h-14 items-center gap-2.5", collapsed ? "justify-center px-0" : "px-4")}>
        <StarMark />
        {!collapsed && (
          <span className="text-sm font-semibold tracking-wordmark">STARPORT</span>
        )}
      </div>

      <div className="px-2 pt-2">
        <button
          type="button"
          onClick={() => {
            onNavigate?.();
            openCommandPalette();
          }}
          className={cn(
            "flex",
            rowHeight,
            "w-full items-center gap-2.5 rounded-sm border border-border-1 bg-bg-raised px-3 text-text-3 transition-colors duration-150 ease-standard hover:border-border-2 hover:text-text-2",
            collapsed && "justify-center px-0",
          )}
        >
          <SearchIcon className="size-4 shrink-0" />
          {!collapsed && (
            <>
              <span className="text-sm">Search</span>
              {!inSheet && (
                <kbd className="ml-auto rounded-xs border border-border-1 px-1.5 py-0.5 font-sans text-2xs tracking-caps">
                  ⌘ K
                </kbd>
              )}
            </>
          )}
        </button>
      </div>

      {/* The desktop rail scrolls its nav between a pinned header and footer.
          The sheet scrolls as one column instead, so a phone reader reaches
          every group by one scroll and no list hides behind the footer. */}
      <nav
        aria-label="Console"
        className={cn(
          "flex flex-col px-2 pt-2",
          inSheet ? "shrink-0" : "min-h-0 flex-1 overflow-y-auto",
        )}
      >
        {NAV_SECTIONS.map((section, sectionIndex) => (
          <div key={section.label ?? sectionIndex} className="flex flex-col gap-0.5">
            {sectionIndex > 0 &&
              (collapsed ? (
                <div aria-hidden="true" className="mx-2 my-2 border-t border-border-1" />
              ) : section.label ? (
                <p className="px-3 pb-1 pt-4 text-2xs font-medium uppercase tracking-caps text-text-3">
                  {section.label}
                </p>
              ) : (
                <div aria-hidden="true" className="mx-1 my-2 border-t border-border-1" />
              ))}
            {section.items.map((item) => {
              const Icon = item.icon;
              const rowClassName = cn(
                "relative flex",
                rowHeight,
                "items-center gap-2.5 rounded-sm px-3 text-base font-medium transition-colors duration-150 ease-standard",
                collapsed && "justify-center px-0",
              );
              if (item.fullPage) {
                return (
                  <a
                    key={item.to}
                    href={item.to}
                    aria-label={item.label}
                    title={collapsed ? item.label : undefined}
                    className={cn(rowClassName, "text-text-3 hover:bg-bg-hover hover:text-text-2")}
                  >
                    <Icon className="size-4 shrink-0" />
                    {!collapsed && <span>{item.label}</span>}
                  </a>
                );
              }
              // The link owns its active state. Every page except the
              // overview matches by prefix, so a detail route keeps its
              // list highlighted.
              return (
                <Link
                  key={item.to}
                  to={item.to}
                  onClick={onNavigate}
                  aria-label={item.label}
                  title={collapsed ? item.label : undefined}
                  activeOptions={{ exact: item.to === "/" }}
                  activeProps={{ "aria-current": "page" }}
                  className={rowClassName}
                  inactiveProps={{
                    className: "text-text-3 hover:bg-bg-hover hover:text-text-2",
                  }}
                >
                  {({ isActive }) => (
                    <>
                      {isActive && (
                        <span
                          aria-hidden="true"
                          className="absolute inset-y-1.5 left-0 w-0.5 rounded-full bg-accent"
                        />
                      )}
                      <Icon className="size-4 shrink-0" />
                      {!collapsed && <span>{item.label}</span>}
                    </>
                  )}
                </Link>
              );
            })}
          </div>
        ))}
      </nav>

      <div className={cn("flex flex-col gap-0.5 border-t border-border-1 p-2", inSheet && "mt-auto")}>
        <GatewayStatus collapsed={collapsed} />
        <ThemeToggle collapsed={collapsed} inSheet={inSheet} />
        <a
          href="https://github.com/agentstation/starport"
          target="_blank"
          rel="noreferrer"
          className={cn(FOOTER_ITEM, inSheet && "h-11", collapsed && "justify-center px-0")}
        >
          <GitHubMark className="size-4 shrink-0" />
          {!collapsed && (
            <>
              <span>GitHub</span>
              <NewTabIcon aria-hidden="true" className="size-3 shrink-0" />
            </>
          )}
        </a>
        {!inSheet && (
          <Tooltip>
            <TooltipTrigger
              render={
                <button
                  type="button"
                  onClick={onCollapse}
                  aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
                  aria-expanded={!collapsed}
                  aria-controls={SIDEBAR_ID}
                  className={cn(FOOTER_ITEM, collapsed && "justify-center px-0")}
                />
              }
            >
              {collapsed ? (
                <PanelLeftOpen className="size-4 shrink-0" />
              ) : (
                <>
                  <PanelLeftClose className="size-4 shrink-0" />
                  <span>Collapse</span>
                </>
              )}
            </TooltipTrigger>
            <TooltipContent side="right">
              {collapsed ? "Expand sidebar" : "Collapse sidebar"}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
    </>
  );
}

// The small-screen top bar is this tall. Chat reads the space above the
// main column through the --app-banner variable to size its own layout.
const TOP_BAR_HEIGHT = "3rem";

// CATALOG_GAP is the air between the floating catalog chip and whatever a
// page puts at the right end of its title line.
const CATALOG_GAP = 16;

// CatalogOverlay floats one row over the title line of a wide screen: the
// catalog chip, then the page's title-line actions (see TitleActions), so
// the primary action keeps the far right. It takes no vertical space of
// its own: the row is centered on the line the page title occupies, so the
// wordmark, the title, the chip, and the actions read as one row. The
// overlay measures itself and publishes its width as --catalog-clearance,
// and the page container pads the first row of every page by that amount,
// so a long title or description never runs under the row.
function CatalogOverlay({
  className,
  onWidth,
  onTarget,
}: {
  className: string;
  onWidth: (width: number) => void;
  onTarget: (node: HTMLDivElement | null) => void;
}) {
  const ref = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const node = ref.current;
    if (node === null || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      onWidth(entry?.contentRect.width ?? 0);
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, [onWidth]);
  return (
    <div
      data-testid="catalog-slot"
      ref={ref}
      className={cn("absolute z-20 flex h-8 items-center gap-4", className)}
    >
      <CatalogIndicator />
      <div
        ref={onTarget}
        data-testid="title-actions"
        className="flex items-center gap-3 empty:hidden"
      />
    </div>
  );
}

export function Shell({ children }: { children: ReactNode }) {
  // The wide tier keeps the operator's collapse preference. The compact tier
  // is always the rail, and "expand" opens the full sidebar as an overlay
  // that closes on navigation, on Escape, or on a click outside it.
  const [preferCollapsed, setPreferCollapsed] = useState(
    () => localStorage.getItem(COLLAPSE_KEY) === "1",
  );
  useEffect(() => {
    localStorage.setItem(COLLAPSE_KEY, preferCollapsed ? "1" : "0");
  }, [preferCollapsed]);

  const tier = useShellTier();
  const small = tier === "phone";
  const compact = tier === "compact";
  const [overlayOpen, setOverlayOpen] = useState(false);
  useEffect(() => {
    if (!compact) setOverlayOpen(false);
  }, [compact]);
  useEffect(() => {
    if (!overlayOpen) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOverlayOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [overlayOpen]);
  const collapsed = compact ? !overlayOpen : preferCollapsed;
  const onCollapse = compact
    ? () => setOverlayOpen((open) => !open)
    : () => setPreferCollapsed((value) => !value);
  const [navOpen, setNavOpen] = useState(false);

  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const openGateway = useOpenGateway();

  const above = [
    small ? TOP_BAR_HEIGHT : null,
    openGateway ? BANNER_HEIGHT : null,
  ].filter((part): part is string => part !== null);
  // The chip floats over the title line, so its width is the only space a
  // page yields to it.
  const [chipWidth, setChipWidth] = useState(0);
  const [actionsTarget, setActionsTarget] = useState<HTMLDivElement | null>(null);
  const clearance = small || chipWidth === 0 ? "0px" : `${chipWidth + CATALOG_GAP}px`;
  const aboveMain = above.length === 0 ? "0px" : above.length === 1 ? above[0] : `calc(${above.join(" + ")})`;

  return (
    <TooltipProvider>
    <div className={cn("flex min-h-screen bg-bg-canvas text-text-1", small && "flex-col")}>
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-50 focus:rounded-sm focus:border focus:border-border-2 focus:bg-bg-raised focus:px-3 focus:py-2 focus:text-sm focus:text-text-1"
      >
        Skip to content
      </a>
      {small ? (
        <Suspense
          fallback={<header className="h-12 shrink-0 border-b border-border-1 bg-bg-panel" />}
        >
          <SmallScreenNav
            open={navOpen}
            onOpenChange={setNavOpen}
            onSearch={openCommandPalette}
            status={<CatalogIndicator small />}
            brand={
              <>
                <StarMark />
                <span className="text-sm font-semibold tracking-wordmark">STARPORT</span>
              </>
            }
            body={
              <SidebarBody
                collapsed={false}
                inSheet
                onCollapse={() => {}}
                onNavigate={() => setNavOpen(false)}
              />
            }
          />
        </Suspense>
      ) : (
        <>
          {overlayOpen && (
            <div
              aria-hidden="true"
              data-testid="sidebar-backdrop"
              onClick={() => setOverlayOpen(false)}
              className="fixed inset-0 z-30 bg-black/20"
            />
          )}
          <aside
            id={SIDEBAR_ID}
            className={cn(
              "fixed inset-y-0 left-0 flex flex-col border-r border-border-1 bg-bg-panel transition-width duration-150 ease-standard",
              collapsed ? "w-16" : "w-60",
              overlayOpen && "z-40 shadow-overlay",
            )}
          >
            <SidebarBody
              collapsed={collapsed}
              inSheet={false}
              onCollapse={onCollapse}
              onNavigate={compact ? () => setOverlayOpen(false) : undefined}
            />
          </aside>
        </>
      )}

      <main
        id="main"
        tabIndex={-1}
        style={
          {
            "--app-banner": aboveMain,
            "--catalog-clearance": clearance,
          } as React.CSSProperties
        }
        className={cn(
          "min-w-0 flex-1 transition-margin duration-150 ease-standard",
          !small && (compact || preferCollapsed ? "ml-16" : "ml-60"),
        )}
      >
        {openGateway && <OpenGatewayBanner />}
        {pathname === "/chat" ? (
          // Chat owns its full-height layout (thread sidebar + column). The
          // chip sits at the right end of its 48 px top bar.
          <div className="relative">
            {!small && (
              <CatalogOverlay className="right-3 top-2" onWidth={setChipWidth} onTarget={setActionsTarget} />
            )}
            {children}
          </div>
        ) : (
          // The chip is centered on the 28 px line the page title occupies,
          // 24 px below the top, so the title and the chip share one row.
          // The first row of a page yields the chip's width at its right end.
          // The root layout puts each page in an AccessGate wrapper
          // ([data-access-gate], no box) and the route skeleton beside it.
          // The padding goes to the first row of the skeleton or of the page
          // in that wrapper, never to the full page, so the rows below the
          // header keep the full column width.
          <div className="relative mx-auto max-w-[1280px] @container">
            {!small && (
              <CatalogOverlay
                className="right-4 top-[22px] md:right-8"
                onWidth={setChipWidth}
                onTarget={setActionsTarget}
              />
            )}
            <div className="px-4 pt-6 pb-6 md:px-8 md:pb-8 [&>:not([data-access-gate])>:first-child]:pr-(--catalog-clearance) [&>[data-access-gate]>*>:first-child]:pr-(--catalog-clearance)">
              <TitleActionsTarget.Provider value={small ? null : actionsTarget}>
                {children}
              </TitleActionsTarget.Provider>
            </div>
          </div>
        )}
      </main>
      <CommandPalette />
      <Toaster />
    </div>
    </TooltipProvider>
  );
}
