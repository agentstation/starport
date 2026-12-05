import { useQuery } from "@tanstack/react-query";
import { Brain, Check, Eye, Globe, Star, Wrench } from "lucide-react";
import { useEffect, useId, useMemo, useRef, useState } from "react";

import { type Model } from "@/lib/api";
import { queries } from "@/lib/queries";
import { formatContext, formatPriceLine, providerLabel } from "@/lib/format";
import { chattableModels } from "@/lib/modelFilter";

import { QueryError } from "@/components/ui/QueryError";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// ModelPicker is the chat model combobox (DESIGN.md): search, pinned
// models first, presets, then provider groups. Rows show capability
// badges and catalog facts from the live /models response — the picker
// never carries model data of its own. The composer places it in a
// popover; this component owns the search, the cursor, and what the
// screen reader hears about the highlighted row.

export type PickerItem =
  | { kind: "model"; id: string; model: Model }
  | { kind: "preset"; id: string; description?: string };

type Section = { label: string; items: PickerItem[] };

function modelCapabilities(model: Model): {
  vision: boolean;
  reasoning: boolean;
  tools: boolean;
  webSearch: boolean;
} {
  const params = model.supported_parameters ?? [];
  return {
    vision: (model.architecture?.input_modalities ?? []).includes("image"),
    reasoning: params.some((p) => p === "reasoning" || p === "include_reasoning"),
    tools: params.includes("tools"),
    webSearch: params.includes("web_search_options"),
  };
}

export function supportsReasoning(model: Model | undefined): boolean {
  return model ? modelCapabilities(model).reasoning : false;
}

export function supportsVision(model: Model | undefined): boolean {
  return model ? modelCapabilities(model).vision : false;
}

function CapabilityBadges({ model }: { model: Model }) {
  const caps = modelCapabilities(model);
  if (!caps.vision && !caps.reasoning && !caps.tools && !caps.webSearch) return null;
  return (
    <span className="flex items-center gap-1 text-text-3">
      {caps.vision && <Eye role="img" className="size-3" aria-label="Vision" />}
      {caps.reasoning && <Brain role="img" className="size-3" aria-label="Reasoning" />}
      {caps.tools && <Wrench role="img" className="size-3" aria-label="Tools" />}
      {caps.webSearch && <Globe role="img" className="size-3" aria-label="Web search" />}
    </span>
  );
}

function modelFacts(model: Model): string {
  const parts: string[] = [];
  const context = formatContext(model.context_length);
  if (context !== "—") parts.push(context);
  const price = formatPriceLine(model.pricing?.prompt, model.pricing?.completion);
  if (price !== "—") parts.push(price);
  return parts.join(" · ");
}

export function ModelPicker({
  value,
  favorites,
  onToggleFavorite,
  onSelect,
  onClose,
}: {
  value: string;
  favorites: Set<string>;
  onToggleFavorite: (id: string) => void;
  onSelect: (id: string) => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [cursor, setCursor] = useState(0);
  const id = useId();
  const listId = `${id}-list`;
  const optionId = (index: number) => `${id}-option-${index}`;
  const listRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const models = useQuery({
    ...queries.models(),
  });
  // Presets are optional context; a locked endpoint just hides the group.
  const presets = useQuery({
    ...queries.presets(),
  });
  const catalog = useQuery({
    ...queries.providerCatalog(),
  });

  const sections = useMemo<Section[]>(() => {
    const needle = query.trim().toLowerCase();
    const matches = (haystack: string) =>
      !needle || haystack.toLowerCase().includes(needle);

    const all = chattableModels(models.data ?? []);
    const pinned: PickerItem[] = [];
    const byProvider = new Map<string, PickerItem[]>();
    for (const model of all) {
      if (!matches(`${model.id} ${model.name ?? ""}`)) continue;
      const item: PickerItem = { kind: "model", id: model.id, model };
      if (favorites.has(model.id)) {
        pinned.push(item);
        continue;
      }
      const provider = model.id.split("/")[0] ?? "other";
      const group = byProvider.get(provider);
      if (group) {
        group.push(item);
      } else {
        byProvider.set(provider, [item]);
      }
    }

    const presetItems: PickerItem[] = (presets.data ?? [])
      .map((preset) => ({
        kind: "preset" as const,
        id: `@preset/${preset.name}`,
        description: preset.description,
      }))
      .filter((item) => matches(item.id));

    const result: Section[] = [];
    if (pinned.length) result.push({ label: "Pinned", items: pinned });
    if (presetItems.length) result.push({ label: "Presets", items: presetItems });
    const names = new Map(
      (catalog.data ?? []).map((entry) => [entry.id, entry.name]),
    );
    for (const provider of [...byProvider.keys()].sort()) {
      result.push({
        label: providerLabel(provider, names.get(provider)),
        items: byProvider.get(provider) ?? [],
      });
    }
    return result;
  }, [models.data, presets.data, catalog.data, favorites, query]);

  const flat = useMemo(() => sections.flatMap((section) => section.items), [sections]);

  useEffect(() => {
    setCursor(0);
  }, [query]);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  useEffect(() => {
    listRef.current
      ?.querySelector(`[data-index="${cursor}"]`)
      ?.scrollIntoView({ block: "nearest" });
  }, [cursor]);

  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      setCursor((prev) => Math.min(prev + 1, flat.length - 1));
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      setCursor((prev) => Math.max(prev - 1, 0));
    } else if (event.key === "Home") {
      event.preventDefault();
      setCursor(0);
    } else if (event.key === "End") {
      event.preventDefault();
      setCursor(flat.length - 1);
    } else if (event.key === "Enter") {
      event.preventDefault();
      const chosen = flat[cursor];
      if (chosen) onSelect(chosen.id);
    } else if (event.key === "Escape") {
      event.preventDefault();
      onClose();
    }
  };

  let index = -1;
  return (
    <div onKeyDown={onKeyDown} className="flex flex-col">
      <div className="border-b border-border-1 p-2">
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-autocomplete="list"
          aria-controls={listId}
          aria-activedescendant={flat.length > 0 ? optionId(cursor) : undefined}
          aria-label="Search models and presets"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Search models and presets…"
          autoComplete="off"
          spellCheck={false}
          className="h-8 w-full rounded-sm bg-bg-canvas px-2.5 text-sm text-text-1 outline-none placeholder:text-text-3"
        />
      </div>
      {/* The loading, failure, and empty rows are not options, so they sit
          beside the listbox: a listbox holds only options and groups. */}
      {models.isPending && (
        <div className="flex flex-col gap-2.5 px-3 py-2">
          <Skeleton className="h-3.5 w-3/5" />
          <Skeleton className="h-3.5 w-2/5" />
          <Skeleton className="h-3.5 w-1/2" />
          <Skeleton className="h-3.5 w-1/3" />
        </div>
      )}
      {models.isError && (
        <QueryError
          variant="inset"
          what="models"
          error={models.error}
          onRetry={() => void models.refetch()}
          fix={{ label: "Check the key in Settings", to: "/settings" }}
        />
      )}
      {!models.isPending && !models.isError && flat.length === 0 && (
        <p className="px-3 py-2 text-sm text-text-3">No matches.</p>
      )}
      <div
        ref={listRef}
        id={listId}
        role="listbox"
        aria-label="Models"
        className={cn("max-h-[min(60vh,26rem)] overflow-y-auto", flat.length > 0 && "py-1")}
      >
        {sections.map((section, sectionIndex) => (
          <div
            key={section.label}
            role="group"
            aria-labelledby={`${id}-group-${sectionIndex}`}
          >
            <p
              id={`${id}-group-${sectionIndex}`}
              className="px-3 pb-1 pt-2 text-xs font-medium text-text-3"
            >
              {section.label}
            </p>
            {section.items.map((item) => {
              index += 1;
              const rowIndex = index;
              const active = rowIndex === cursor;
              const selected = item.id === value;
              const pinnable = item.kind === "model";
              return (
                <div
                  key={`${section.label}:${item.id}`}
                  id={optionId(rowIndex)}
                  data-index={rowIndex}
                  role="option"
                  aria-selected={selected}
                  onMouseEnter={() => setCursor(rowIndex)}
                  onClick={() => onSelect(item.id)}
                  className={cn(
                    "group flex cursor-pointer items-start gap-2 px-3 py-1.5",
                    active && "bg-bg-hover",
                  )}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate text-sm text-text-1">
                        {item.kind === "model"
                          ? (item.model.name ?? item.id)
                          : item.id}
                      </span>
                      {item.kind === "model" && (
                        <CapabilityBadges model={item.model} />
                      )}
                      {selected && (
                        <Check aria-hidden="true" className="size-3.5 shrink-0 text-accent" />
                      )}
                    </div>
                    <p className="truncate font-mono text-xs text-text-3">
                      {item.kind === "model"
                        ? item.id
                        : (item.description ?? "Preset")}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5 pt-0.5">
                    {item.kind === "model" && (
                      <span className="text-xs text-text-3">
                        {modelFacts(item.model)}
                      </span>
                    )}
                    {pinnable && (
                      <button
                        type="button"
                        onClick={(event) => {
                          event.stopPropagation();
                          onToggleFavorite(item.id);
                        }}
                        aria-label={
                          favorites.has(item.id)
                            ? `Unpin ${item.id}`
                            : `Pin ${item.id}`
                        }
                        className={cn(
                          "rounded-xs p-0.5 transition-colors duration-150 ease-standard",
                          favorites.has(item.id)
                            ? "text-accent"
                            : "text-text-3 opacity-0 hover:text-text-2 focus-visible:opacity-100 group-hover:opacity-100",
                          active && "opacity-100",
                        )}
                      >
                        <Star aria-hidden="true"
                          className="size-3.5"
                          fill={favorites.has(item.id) ? "currentColor" : "none"}
                        />
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
}
