import { Check, Copy } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { report } from "@/lib/mutations";
import { cn } from "@/lib/utils";

// CopyButton copies text, says "Copied" for two seconds where a screen
// reader hears it, and reports a copy the browser refused.
export function CopyButton({
  text,
  label,
  subject,
  className,
}: {
  text: string | (() => string);
  label?: string;
  // subject names what the button copies when no visible label says it, so
  // an icon-only chip still has a distinct accessible name ("Copy {subject}").
  subject?: string;
  // className lets a caller size or align the chip inside its own row, for
  // example a label column that is the copy control of the row.
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  const copy = async () => {
    const value = typeof text === "function" ? text() : text;
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 2000);
    } catch {
      report("Copy failed. Select the text and copy it by hand.");
    }
  };

  const Icon = copied ? Check : Copy;
  const named = label ?? subject;
  const name = named ? `Copy ${named}` : "Copy";
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            onClick={copy}
            aria-label={name}
            className={cn(
              "flex h-7 max-md:min-h-11 max-md:min-w-11 shrink-0 items-center gap-1.5 rounded-xs px-1.5 text-xs transition-colors duration-150 ease-standard hover:bg-bg-hover",
              // An icon-only control centers its icon in the 44px square; a
              // labeled one keeps its text where the row starts it.
              !label && "max-md:justify-center",
              copied ? "text-success" : "text-text-3 hover:text-text-2",
              className,
            )}
          />
        }
      >
        <Icon className="size-3.5" />
        <span role="status">{copied ? "Copied" : label}</span>
      </TooltipTrigger>
      <TooltipContent>{name}</TooltipContent>
    </Tooltip>
  );
}
