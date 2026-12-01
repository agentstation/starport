import type { MouseEvent, ReactNode } from "react";

// sectionId is the anchor a settings section answers to, from its title.
export function sectionId(title: string): string {
  return `settings-${title.toLowerCase().replace(/[^a-z0-9]+/g, "-")}`;
}

// Settings share flat sections, dividers, and readable help text.
export function Section({
  title,
  description,
  children,
}: {
  title: string;
  description?: string;
  children: ReactNode;
}) {
  return (
    <section
      id={sectionId(title)}
      className="scroll-mt-6 border-t border-border-1 py-6 first:border-t-0 first:pt-0"
    >
      <h2 tabIndex={-1} className="text-md font-semibold text-text-1 outline-none">
        {title}
      </h2>
      {description && <p className="mt-1 text-md text-text-2">{description}</p>}
      <div className="mt-4">{children}</div>
    </section>
  );
}

// SectionIndex is the sticky list of section titles beside a long settings
// page (DESIGN.md section index). It shows from @5xl up, where the page has a
// spare column. An entry jumps at once rather than animating the scroll
// across a long page, and moves focus to the section title so the next Tab
// starts inside the section the reader chose.
export function SectionIndex({ titles }: { titles: readonly string[] }) {
  const jump = (event: MouseEvent<HTMLAnchorElement>, id: string) => {
    const target = document.getElementById(id);
    if (!target) return;
    event.preventDefault();
    target.scrollIntoView({ block: "start" });
    target.querySelector<HTMLElement>("h2")?.focus({ preventScroll: true });
  };
  return (
    <nav aria-label="Settings sections" className="hidden @5xl:block">
      <ul className="sticky top-6 flex flex-col border-l border-border-1">
        {titles.map((title) => {
          const id = sectionId(title);
          return (
            <li key={id}>
              <a
                href={`#${id}`}
                onClick={(event) => jump(event, id)}
                className="-ml-px block border-l border-transparent py-1 pl-3 text-sm text-text-3 transition-colors duration-150 ease-standard hover:border-border-2 hover:text-text-1"
              >
                {title}
              </a>
            </li>
          );
        })}
      </ul>
    </nav>
  );
}
