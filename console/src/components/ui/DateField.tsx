import { CalendarDays, X } from "lucide-react";
import { lazy, Suspense, useState } from "react";

import { INPUT_CLASS } from "@/components/ui/Form";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";

const Calendar = lazy(() =>
  import("@/components/ui/calendar").then((module) => ({ default: module.Calendar })),
);

// The field carries the date as an ISO day, so a form reads and writes
// the same shape the gateway does and no time zone shifts the chosen day.
const ISO_DAY = /^(\d{4})-(\d{2})-(\d{2})$/;

export function parseIsoDay(value: string): Date | undefined {
  const match = ISO_DAY.exec(value);
  if (!match) return undefined;
  return new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]));
}

export function formatIsoDay(date: Date): string {
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return `${date.getFullYear()}-${month}-${day}`;
}

const dayLabel = new Intl.DateTimeFormat(undefined, {
  year: "numeric",
  month: "short",
  day: "numeric",
});

const instantLabel = new Intl.DateTimeFormat(undefined, {
  year: "numeric",
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  hourCycle: "h23",
});

// With time, the field carries an ISO instant (the shape toISOString
// writes) and edits it in the reader's zone to the minute.
const TIME_OF_DAY = /^([01]?\d|2[0-3]):([0-5]\d)$/;

function parseInstant(value: string): Date | undefined {
  if (!value) return undefined;
  const at = new Date(value);
  return Number.isNaN(at.getTime()) ? undefined : at;
}

function timeOf(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

// atTime puts a day at a local time of day. It returns undefined when the
// time is not a 24-hour HH:MM.
function atTime(day: Date, time: string): Date | undefined {
  const match = TIME_OF_DAY.exec(time.trim());
  if (!match) return undefined;
  return new Date(day.getFullYear(), day.getMonth(), day.getDate(), Number(match[1]), Number(match[2]));
}

// DateField is the shadcn date picker: a button that reads the chosen day
// and opens a month grid in a popover. It replaces the browser's own date
// and date-and-time inputs, whose look and keyboard model differed by browser.
//
// By default the value is an ISO day ("2026-09-30"). With time, the value is
// an ISO instant ("2026-09-30T21:45:00.000Z"), the popover adds a 24-hour
// HH:MM field under the grid, and a pick keeps the popover open so the
// reader can set the time. An empty string means no value in both shapes.
export function DateField({
  value,
  onChange,
  placeholder = "No date",
  clearable = true,
  time = false,
  defaultTime = "00:00",
  id,
  ...control
}: {
  value: string;
  onChange: (next: string) => void;
  placeholder?: string;
  clearable?: boolean;
  // time switches the value to an ISO instant and adds the time field.
  time?: boolean;
  // defaultTime is the HH:MM a picked day takes when the field had no value.
  defaultTime?: string;
  id?: string;
  "aria-describedby"?: string;
  "aria-invalid"?: boolean | "true" | "false";
  "aria-required"?: boolean | "true" | "false";
}) {
  const [open, setOpen] = useState(false);
  const selected = time ? parseInstant(value) : parseIsoDay(value);
  const shown = selected ? timeOf(selected) : defaultTime;
  // The draft follows the value; between commits it holds what the reader
  // types, so a half-typed time does not snap back.
  const [draft, setDraft] = useState(shown);
  const [synced, setSynced] = useState(shown);
  if (synced !== shown) {
    setSynced(shown);
    setDraft(shown);
  }
  const draftValid = TIME_OF_DAY.test(draft.trim());

  const pick = (day: Date | undefined) => {
    if (!time) {
      if (day) onChange(formatIsoDay(day));
      setOpen(false);
      return;
    }
    // A second click on the chosen day keeps it; the clear control clears.
    if (!day) return;
    const at = atTime(day, draftValid ? draft : defaultTime);
    if (at) onChange(at.toISOString());
  };

  return (
    <div className="flex items-center gap-1">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          id={id}
          className={cn(
            INPUT_CLASS,
            "flex flex-1 items-center gap-2 text-left",
            !selected && "text-text-3",
          )}
          {...control}
        >
          <CalendarDays className="size-4 shrink-0 text-text-3" />
          <span className="flex-1 truncate">
            {selected ? (time ? instantLabel : dayLabel).format(selected) : placeholder}
          </span>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-auto p-0">
          <Suspense
            fallback={<div className="h-64 w-64 animate-pulse rounded-sm bg-bg-hover" />}
          >
            <Calendar
              mode="single"
              selected={selected}
              defaultMonth={selected}
              onSelect={pick}
            />
          </Suspense>
          {time && (
            <label className="flex items-center gap-2 border-t border-border-1 px-3 py-2 text-xs text-text-3">
              Time
              <input
                value={draft}
                inputMode="numeric"
                placeholder="HH:MM"
                aria-label="Time, 24-hour HH:MM"
                aria-invalid={!draftValid}
                onChange={(event) => {
                  const next = event.target.value;
                  setDraft(next);
                  const at = selected && atTime(selected, next);
                  if (at) onChange(at.toISOString());
                }}
                className={cn(INPUT_CLASS, "w-24 font-mono tabular-nums")}
              />
            </label>
          )}
        </PopoverContent>
      </Popover>
      {clearable && selected && (
        <button
          type="button"
          onClick={() => onChange("")}
          aria-label="Clear date"
          className="flex size-9 max-md:size-11 shrink-0 items-center justify-center rounded-sm text-text-3 transition-colors duration-150 ease-standard hover:bg-bg-hover hover:text-text-1"
        >
          <X className="size-4" />
        </button>
      )}
    </div>
  );
}
