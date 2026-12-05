import { useQuery } from "@tanstack/react-query";
import {
  ArrowUp,
  AudioLines,
  Brain,
  ChevronDown,
  Columns2,
  FileText,
  Plus,
  SlidersHorizontal,
  Square,
  X,
} from "lucide-react";
import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";

import { ModelPicker, supportsReasoning } from "@/components/chat/ModelPicker";
import { Button } from "@/components/ui/button";
import { INPUT_CLASS, TEXTAREA_CLASS } from "@/components/ui/Form";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Sheet, SheetContent, SheetTrigger } from "@/components/ui/sheet";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { Select } from "@/components/ui/Select";
import { queries } from "@/lib/queries";
import { useShellTier } from "@/lib/useMediaQuery";
import {
  ATTACHMENT_ACCEPT,
  ATTACHMENT_KINDS,
  modelAccepts,
  readAttachment,
} from "@/lib/attachments";
import type { Attachment, AttachmentKind } from "@/lib/attachments";
import { SEMANTIC_CACHE_HEADER, type ChatParams } from "@/lib/chatStore";
import { cn } from "@/lib/utils";

// Composer is the DESIGN.md chat input card: one rounded surface with
// the textarea on top and a control bar below — attach button left;
// model picker, effort selector, params, and send/stop right. Presets
// live in the model picker, not here. Enter sends, Shift+Enter inserts
// a newline, Escape stops a stream.

const MAX_TEXTAREA_HEIGHT = 240;
const MAX_ATTACHMENTS = 4;

// ATTACHMENT_LABELS names each control. A disabled control states why it
// is disabled, because the two reasons ask for different things from the
// reader: a compare session has to end, and an unsupported kind needs
// another model.
const ATTACHMENT_LABELS: Record<
  AttachmentKind,
  { button: string; input: string; compare: string; unsupported: string }
> = {
  image: {
    button: "Attach image",
    input: "Attach images",
    compare: "Image attachments are unavailable in compare mode",
    unsupported: "This model does not accept image input",
  },
  audio: {
    button: "Attach audio",
    input: "Attach audio files",
    compare: "Audio attachments are unavailable in compare mode",
    unsupported: "This model does not accept audio input",
  },
  document: {
    button: "Attach document",
    input: "Attach documents",
    compare: "Document attachments are unavailable in compare mode",
    unsupported: "This model does not accept document input",
  },
};

const ATTACHMENT_ICONS: Record<AttachmentKind, typeof Plus> = {
  image: Plus,
  audio: AudioLines,
  document: FileText,
};

const EFFORT_CHOICES = [
  { value: "", label: "Default effort" },
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
];

function shortModelName(model: string): string {
  if (!model) return "Choose model";
  if (model.startsWith("@preset/")) return model;
  const slash = model.indexOf("/");
  return slash >= 0 ? model.slice(slash + 1) : model;
}

// BarButton is one control in the composer bar. The label is the
// accessible name and the tooltip; the trigger variants of the popover
// primitives render through it, so it forwards every button prop.
function BarButton({
  label,
  active,
  className,
  children,
  ...props
}: {
  label: string;
  active?: boolean;
  children?: ReactNode;
} & Omit<ComponentProps<"button">, "aria-label" | "title">) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type="button"
            aria-label={label}
            className={cn(
              "flex h-8 items-center justify-center gap-1 rounded-sm px-2 text-sm transition-colors duration-150 ease-standard max-md:h-11 max-md:min-w-11",
              active ? "bg-bg-hover text-text-1" : "text-text-3 hover:bg-bg-hover hover:text-text-2",
              "disabled:cursor-not-allowed disabled:text-text-3 disabled:hover:bg-transparent",
              className,
            )}
            {...props}
          />
        }
      >
        {children}
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

// AttachControl is one attachment kind: a hidden file input and the bar
// button that opens it. Each kind owns its own input so the picker filter
// matches the control the reader pressed.
function AttachControl({
  kind,
  enabled,
  compareActive,
  onFiles,
}: {
  kind: AttachmentKind;
  enabled: boolean;
  compareActive: boolean;
  onFiles: (files: FileList | null) => void;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  const labels = ATTACHMENT_LABELS[kind];
  const Icon = ATTACHMENT_ICONS[kind];
  return (
    <>
      <input
        ref={inputRef}
        type="file"
        accept={ATTACHMENT_ACCEPT[kind]}
        multiple
        aria-label={labels.input}
        className="hidden"
        onChange={(event) => {
          onFiles(event.target.files);
          event.target.value = "";
        }}
      />
      <BarButton
        onClick={() => inputRef.current?.click()}
        label={
          enabled
            ? labels.button
            : compareActive
              ? labels.compare
              : labels.unsupported
        }
        disabled={!enabled}
      >
        <Icon aria-hidden="true" className="size-4" />
      </BarButton>
    </>
  );
}

// Popover anchors a panel above the control bar (the composer sits at
// the bottom of the page, so everything opens upward).
// ParamsPopover is the request-parameter form. It renders as popover
// content, so the caller owns the trigger and the open state.
function ParamsPopover({
  params,
  onChange,
}: {
  params: ChatParams;
  onChange: (next: ChatParams) => void;
}) {
  const field = (label: string, control: ReactNode) => (
    <label className="block">
      <span className="mb-1 block text-xs text-text-3">{label}</span>
      {control}
    </label>
  );
  return (
    <PopoverContent side="top" align="end" aria-label="Request parameters" className="w-80">
      <div className="flex flex-col gap-3">
        {field(
          "System prompt",
          <textarea
            value={params.system}
            onChange={(event) => onChange({ ...params, system: event.target.value })}
            rows={3}
            className={cn(TEXTAREA_CLASS, "w-full text-sm")}
          />,
        )}
        <div className="grid grid-cols-2 gap-3">
          {field(
            "Temperature",
            <input
              type="number"
              step="0.1"
              min="0"
              max="2"
              value={params.temperature ?? ""}
              onChange={(event) =>
                onChange({
                  ...params,
                  temperature:
                    event.target.value === ""
                      ? null
                      : Number(event.target.value),
                })
              }
              placeholder="default"
              className={cn(INPUT_CLASS, "w-full")}
            />,
          )}
          {field(
            "Max tokens",
            <input
              type="number"
              min="1"
              value={params.maxTokens ?? ""}
              onChange={(event) =>
                onChange({
                  ...params,
                  maxTokens:
                    event.target.value === ""
                      ? null
                      : Number(event.target.value),
                })
              }
              placeholder="default"
              className={cn(INPUT_CLASS, "w-full")}
            />,
          )}
        </div>
        <p className="text-xs text-text-3">
          Provider routing — comma-separated provider IDs.
        </p>
        <div className="grid grid-cols-2 gap-3">
          {field(
            "Order",
            <input
              type="text"
              value={params.order}
              onChange={(event) => onChange({ ...params, order: event.target.value })}
              placeholder="groq, openai"
              className={cn(INPUT_CLASS, "w-full font-mono text-xs")}
            />,
          )}
          {field(
            "Only",
            <input
              type="text"
              value={params.only}
              onChange={(event) => onChange({ ...params, only: event.target.value })}
              className={cn(INPUT_CLASS, "w-full font-mono text-xs")}
            />,
          )}
          {field(
            "Ignore",
            <input
              type="text"
              value={params.ignore}
              onChange={(event) => onChange({ ...params, ignore: event.target.value })}
              className={cn(INPUT_CLASS, "w-full font-mono text-xs")}
            />,
          )}
          {field(
            "Sort",
            <Select
              value={params.sort}
              onChange={(event) => onChange({ ...params, sort: event.target.value })}
              className="w-full"
            >
              <option value="">default</option>
              <option value="price">price</option>
              <option value="throughput">throughput</option>
              <option value="latency">latency</option>
              <option value="spread">spread</option>
            </Select>,
          )}
        </div>
        <label className="flex items-start gap-2 text-xs text-text-3">
          <input
            type="checkbox"
            checked={params.semanticCache ?? false}
            onChange={(event) => onChange({ ...params, semanticCache: event.target.checked })}
            aria-label="Semantic cache"
            className="mt-0.5"
          />
          <span>
            <span className="block text-text-2">Semantic cache</span>
            Sends <code className="font-mono">{SEMANTIC_CACHE_HEADER}: true</code>, so a
            near-duplicate prompt can answer from the cache when the operator
            enabled the layer.
          </span>
        </label>
      </div>
    </PopoverContent>
  );
}

export function Composer({
  draft,
  onDraftChange,
  onSend,
  streaming,
  onStop,
  model,
  onModelChange,
  favorites,
  onToggleFavorite,
  params,
  onParamsChange,
  pickerOpen,
  onPickerOpenChange,
  autoFocus,
  compareActive,
  compareModels,
  onCompareToggle,
  onCompareAdd,
  onCompareRemove,
}: {
  draft: string;
  onDraftChange: (next: string) => void;
  onSend: (text: string, attachments?: Attachment[]) => void;
  streaming: boolean;
  onStop: () => void;
  model: string;
  onModelChange: (next: string) => void;
  favorites: Set<string>;
  onToggleFavorite: (id: string) => void;
  params: ChatParams;
  onParamsChange: (next: ChatParams) => void;
  pickerOpen: boolean;
  onPickerOpenChange: (open: boolean) => void;
  autoFocus?: boolean;
  // Compare mode (CM12): when active, the picker attaches models as
  // chips beside its trigger instead of switching the session model.
  compareActive?: boolean;
  compareModels?: string[];
  onCompareToggle?: () => void;
  onCompareAdd?: (id: string) => void;
  onCompareRemove?: (id: string) => void;
}) {
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const small = useShellTier() === "phone";
  const [menu, setMenu] = useState<"none" | "effort" | "params">("none");
  // Attached media; it ships with the next send.
  const [attachments, setAttachments] = useState<Attachment[]>([]);

  const models = useQuery({
    ...queries.models(),
  });

  const selectedModel = models.data?.find((entry) => entry.id === model);
  const reasoning = supportsReasoning(selectedModel);
  const effort = params.effort ?? "";
  // A control is live only for a model that reads its kind. Compare mode
  // sends one text prompt to several models, so it accepts none.
  const accepts = (kind: AttachmentKind) =>
    !compareActive && modelAccepts(selectedModel, kind);
  // A switch to a model that reads less drops what it cannot read, rather
  // than silently sending content the model rejects. The stored draft
  // keeps whatever the new model still accepts.
  const acceptedKinds = ATTACHMENT_KINDS.filter(accepts).join(",");
  useEffect(() => {
    const live = new Set(acceptedKinds ? acceptedKinds.split(",") : []);
    setAttachments((current) => {
      const kept = current.filter((item) => live.has(item.kind));
      return kept.length === current.length ? current : kept;
    });
  }, [acceptedKinds]);

  const attachFiles = (files: FileList | null) => {
    for (const file of [...(files ?? [])].slice(0, MAX_ATTACHMENTS)) {
      void readAttachment(file).then((attachment) => {
        if (!attachment || !accepts(attachment.kind)) return;
        setAttachments((current) =>
          current.length >= MAX_ATTACHMENTS ? current : [...current, attachment],
        );
      });
    }
  };

  // Auto-grow the textarea between one and ~10 rows.
  useEffect(() => {
    const textarea = textareaRef.current;
    if (!textarea) return;
    textarea.style.height = "auto";
    textarea.style.height = `${Math.min(textarea.scrollHeight, MAX_TEXTAREA_HEIGHT)}px`;
  }, [draft]);

  useEffect(() => {
    if (autoFocus) textareaRef.current?.focus();
  }, [autoFocus]);

  const compareCount = compareModels?.length ?? 0;

  const send = () => {
    const text = draft.trim();
    if (!text || streaming) return;
    if (compareActive ? compareCount < 2 : !model) return;
    onSend(text, attachments.length ? attachments : undefined);
    setAttachments([]);
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      send();
    } else if (event.key === "Escape" && streaming) {
      event.preventDefault();
      onStop();
    }
  };

  const canSend =
    Boolean(draft.trim()) &&
    (compareActive ? compareCount >= 2 : Boolean(model));

  return (
    <div
      data-focus-ring="card"
      className="relative rounded-xl border border-border-2 bg-bg-raised transition-colors duration-150 ease-standard"
    >
      <textarea
        data-focus-ring="field"
        ref={textareaRef}
        value={draft}
        onChange={(event) => onDraftChange(event.target.value)}
        onKeyDown={onKeyDown}
        rows={1}
        placeholder={compareActive ? "Message every attached model…" : "Message the model…"}
        aria-label="Message"
        className="w-full resize-none bg-transparent px-4 pb-1 pt-3.5 text-base text-text-1 outline-none placeholder:text-text-3 max-md:min-h-11"
      />
      {attachments.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 px-3 pb-1">
          {attachments.map((attachment, index) => (
            <span
              key={`${index}-${attachment.url.slice(-24)}`}
              className="relative inline-flex items-center overflow-hidden rounded-md border border-border-2"
            >
              {attachment.kind === "image" ? (
                <img
                  src={attachment.url}
                  alt={`Attachment ${index + 1}`}
                  className="size-14 object-cover"
                />
              ) : (
                // A sound file and a document have nothing to show, so the
                // chip carries the name the reader picked the file by.
                <span className="flex h-14 items-center gap-1.5 bg-bg-panel pl-2 pr-6 text-xs text-text-2">
                  {attachment.kind === "audio" ? (
                    <AudioLines aria-hidden="true" className="size-3.5 shrink-0 text-text-3" />
                  ) : (
                    <FileText aria-hidden="true" className="size-3.5 shrink-0 text-text-3" />
                  )}
                  <span className="max-w-32 truncate">{attachment.name}</span>
                </span>
              )}
              <button
                type="button"
                onClick={() =>
                  setAttachments((current) =>
                    current.filter((_, position) => position !== index),
                  )
                }
                aria-label={`Remove attachment ${index + 1}`}
                className="group/remove absolute right-0 top-0 flex size-6 items-start justify-end p-0.5 max-md:size-11"
              >
                {/* The dot stays a 16px mark in the corner. The button around
                    it is the target: 24px, 44px below md. */}
                <span className="rounded-full bg-black/60 p-0.5 text-white transition-colors duration-150 ease-standard group-hover/remove:bg-black/80">
                  <X aria-hidden="true" className="size-3" />
                </span>
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-1 px-2 pb-2">
        {ATTACHMENT_KINDS.map((kind) => (
          <AttachControl
            key={kind}
            kind={kind}
            enabled={accepts(kind)}
            compareActive={Boolean(compareActive)}
            onFiles={attachFiles}
          />
        ))}

        {onCompareToggle && (
          <BarButton
            onClick={onCompareToggle}
            label={compareActive ? "Exit compare" : "Compare models"}
            active={compareActive}
          >
            <Columns2 aria-hidden="true" className="size-4" />
            {compareActive && <span>Compare</span>}
          </BarButton>
        )}

        <div className="ml-auto flex flex-wrap items-center justify-end gap-1">
          {compareActive &&
            (compareModels ?? []).map((id) => (
              <span
                key={id}
                className="flex h-7 items-center gap-1 rounded-full border border-border-2 bg-bg-panel pl-2.5 font-mono text-xs text-text-2 max-md:h-11"
                title={id}
              >
                <span className="max-w-36 truncate">{shortModelName(id)}</span>
                <button
                  type="button"
                  onClick={() => onCompareRemove?.(id)}
                  disabled={streaming}
                  aria-label={`Remove ${id} from comparison`}
                  className="flex size-6 shrink-0 items-center justify-center rounded-full text-text-3 transition-colors duration-150 ease-standard hover:bg-bg-hover hover:text-text-1 disabled:opacity-40 max-md:size-11"
                >
                  <X aria-hidden="true" className="size-3" />
                </button>
              </span>
            ))}
          {/* Below the breakpoint the picker is a bottom sheet a thumb
              reaches; above it, a popover anchored to the bar. */}
          {small ? (
            <Sheet
              open={pickerOpen}
              onOpenChange={(open) => {
              onPickerOpenChange(open);
              if (!open) textareaRef.current?.focus();
            }}
            >
              <SheetTrigger render={<BarButton label={compareActive ? "Add model to comparison" : "Choose model"} active={pickerOpen} />}>
              <span className="max-w-48 truncate">
                {compareActive
                  ? `Add model (${compareCount}/4)`
                  : shortModelName(model)}
              </span>
              <ChevronDown aria-hidden="true" className="size-3.5" />
              </SheetTrigger>
              <SheetContent
                side="bottom"
                aria-label="Choose model"
                showCloseButton={false}
                className="gap-0 p-0"
              >
              <ModelPicker
                value={compareActive ? "" : model}
                favorites={favorites}
                onToggleFavorite={onToggleFavorite}
                onSelect={(id) => {
                  if (compareActive) {
                    // Stay open so a set of models can be attached in
                    // one visit; chips give immediate feedback.
                    onCompareAdd?.(id);
                    return;
                  }
                  onModelChange(id);
                  onPickerOpenChange(false);
                  textareaRef.current?.focus();
                }}
                onClose={() => {
                  onPickerOpenChange(false);
                  textareaRef.current?.focus();
                }}
              />
              </SheetContent>
            </Sheet>
          ) : (
          <Popover
              open={pickerOpen}
              onOpenChange={(open) => {
                onPickerOpenChange(open);
                if (!open) textareaRef.current?.focus();
              }}
            >
              <PopoverTrigger
                render={
                  <BarButton
                    label={compareActive ? "Add model to comparison" : "Choose model"}
                    active={pickerOpen}
                  />
                }
              >
                <span className="max-w-48 truncate">
                  {compareActive
                    ? `Add model (${compareCount}/4)`
                    : shortModelName(model)}
                </span>
                <ChevronDown aria-hidden="true" className="size-3.5" />
              </PopoverTrigger>
              <PopoverContent
                side="top"
                align="end"
                aria-label="Choose model"
                initialFocus={false}
                className="w-[400px] max-w-[calc(100vw-2rem)] gap-0 p-0"
              >
                <ModelPicker
                  value={compareActive ? "" : model}
                  favorites={favorites}
                  onToggleFavorite={onToggleFavorite}
                  onSelect={(id) => {
                    if (compareActive) {
                      // Stay open so a set of models can be attached in
                      // one visit; chips give immediate feedback.
                      onCompareAdd?.(id);
                      return;
                    }
                    onModelChange(id);
                    onPickerOpenChange(false);
                    textareaRef.current?.focus();
                  }}
                  onClose={() => {
                    onPickerOpenChange(false);
                    textareaRef.current?.focus();
                  }}
                />
              </PopoverContent>
            </Popover>
          )}

          {reasoning && !compareActive && (
            <Popover
              open={menu === "effort"}
              onOpenChange={(open) => setMenu(open ? "effort" : "none")}
            >
              <PopoverTrigger
                render={<BarButton label="Reasoning effort" active={menu === "effort"} />}
              >
                <Brain aria-hidden="true" className="size-4" />
                {effort && <span className="capitalize">{effort}</span>}
              </PopoverTrigger>
              <PopoverContent
                side="top"
                align="end"
                aria-label="Reasoning effort"
                className="w-56 gap-0 p-1.5"
              >
                {EFFORT_CHOICES.map((choice) => (
                  <button
                    key={choice.value}
                    type="button"
                    onClick={() => {
                      onParamsChange({ ...params, effort: choice.value });
                      setMenu("none");
                    }}
                    className={cn(
                      "flex min-h-8 items-center rounded-sm px-2 text-left text-sm transition-colors duration-150 ease-standard hover:bg-bg-hover max-md:min-h-11",
                      effort === choice.value ? "text-text-1" : "text-text-3",
                    )}
                  >
                    {choice.label}
                  </button>
                ))}
              </PopoverContent>
            </Popover>
          )}

          <Popover
            open={menu === "params"}
            onOpenChange={(open) => setMenu(open ? "params" : "none")}
          >
            <PopoverTrigger
              render={<BarButton label="Request parameters" active={menu === "params"} />}
            >
              <SlidersHorizontal aria-hidden="true" className="size-4" />
            </PopoverTrigger>
            <ParamsPopover params={params} onChange={onParamsChange} />
          </Popover>

          {streaming ? (
            <Button
              type="button"
              variant="secondary"
              size="icon"
              onClick={onStop}
              aria-label="Stop generating"
            >
              <Square aria-hidden="true" className="size-3.5" fill="currentColor" />
            </Button>
          ) : (
            <Button
              type="button"
              variant={canSend ? "default" : "secondary"}
              size="icon"
              onClick={send}
              disabled={!canSend}
              aria-label="Send message"
            >
              <ArrowUp aria-hidden="true" />
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
