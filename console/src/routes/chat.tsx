import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowDown, PanelLeftClose, PanelLeftOpen, PlugZap, X } from "lucide-react";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import { CompareView, useCompare } from "@/components/chat/Compare";
import { Composer } from "@/components/chat/Composer";
import { ReadinessNote } from "@/components/chat/Readiness";
import { AssistantMessage, UserMessage } from "@/components/chat/Messages";
import { supportsReasoning } from "@/components/chat/ModelPicker";
import { ThreadList } from "@/components/chat/ThreadList";
import { Empty } from "@/components/ui/Empty";
import { IconButton } from "@/components/ui/IconButton";
import { PrimaryLink } from "@/components/ui/Form";
import { QueryError } from "@/components/ui/QueryError";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import {
  ApiError,
  completeChat,
  streamChat,
} from "@/lib/api";
import { queries } from "@/lib/queries";
import type { Attachment, ContentPart } from "@/lib/attachments";
import {
  chatProviderUnknown,
  chatReadiness,
  defaultChatModel,
  servableChatModels,
  usableProviderIDs,
} from "@/lib/modelFilter";
import { useAuthorMarks } from "@/lib/useAuthorMarks";
import { useShellTier } from "@/lib/useMediaQuery";
import {
  DEFAULT_PARAMS,
  lastModel,
  loadConversations,
  loadFavorites,
  messageContent,
  newConversation,
  providerPreferences,
  rememberModel,
  requestHeaders,
  saveConversations,
  saveFavorites,
  saveSidebarClosed,
  sidebarClosed,
  statsFromUsage,
  turnAttachments,
  type ChatMessage,
  type ChatParams,
  type Conversation,
} from "@/lib/chatStore";

type ChatSearch = {
  model?: string;
  compare?: true;
};

export const Route = createFileRoute("/chat")({
  // /chat?model=… seeds the next conversation's model (Models page link);
  // &compare=true opens comparison mode with that model pre-selected.
  validateSearch: (search: Record<string, unknown>): ChatSearch => ({
    model: typeof search.model === "string" ? search.model : undefined,
    compare: search.compare === true || search.compare === "true" ? true : undefined,
  }),
  component: ChatPage,
});

const TITLE_LIMIT = 44;
const STARTERS_KEY = "starport.chatStarters";

const STARTER_PROMPTS = [
  "Compare your routing options: what providers can serve this model?",
  "Summarize the trade-offs between streaming and non-streaming APIs.",
  "Write a curl request for an OpenRouter-compatible chat completion.",
  "Explain what a token is and how context windows work.",
];

function truncateTitle(text: string): string {
  const clean = text.replace(/\s+/g, " ").trim();
  return clean.length > TITLE_LIMIT ? `${clean.slice(0, TITLE_LIMIT)}…` : clean;
}

function errorText(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.unauthorized) {
      // A 401 can mean the console key is bad or the routed provider
      // has no credentials — show the gateway's own message when it
      // carries one.
      const generic = !error.message || /^401\b/.test(error.message);
      return generic
        ? "The gateway rejected your API key. Update it in Settings."
        : error.message;
    }
    if (error.status === 402) {
      return `${error.message} — check budgets on the API keys page.`;
    }
    if (error.status === 429) {
      return `${error.message} — wait a moment and try again.`;
    }
    return error.message;
  }
  return error instanceof Error ? error.message : "Request failed.";
}

// requestMessages builds the upstream message list: optional system
// prompt plus every prior non-error turn (legacy behavior). A turn with
// attached media becomes a content-part array.
function requestMessages(
  conversation: Conversation,
): { role: string; content: string | ContentPart[] }[] {
  const messages: { role: string; content: string | ContentPart[] }[] = [];
  const system = conversation.params.system.trim();
  if (system) messages.push({ role: "system", content: system });
  for (const message of conversation.messages) {
    if (message.error) continue;
    if (!message.content) continue;
    messages.push({ role: message.role, content: messageContent(message) });
  }
  return messages;
}

function ChatPage() {
  const navigate = useNavigate();
  const { model: seedModel, compare: seedCompare } = Route.useSearch();

  const [conversations, setConversations] = useState<Conversation[]>(loadConversations);
  const [activeId, setActiveId] = useState<string | null>(null);
  // composerFocus turns true at the first action a reader takes in the chat:
  // opening or starting a thread, sending, or entering compare. Until then
  // the page leaves focus where the browser put it, so the first Tab reaches
  // the skip link; after it, the composer takes focus each time it moves.
  const [composerFocus, setComposerFocus] = useState(false);
  const [favorites, setFavorites] = useState<Set<string>>(loadFavorites);
  // Below the breakpoint the thread list is a sheet, closed until asked
  // for, and its stored preference belongs to the desktop layout only.
  // The thread list is a sheet on every tier but wide: a phone has no room
  // beside the column, and a compact shell already spends its width on the
  // rail. The persisted open state belongs to the wide layout alone.
  const small = useShellTier() !== "wide";
  const [sidebarOpen, setSidebarOpen] = useState(() => !small && !sidebarClosed());
  const [pickerOpen, setPickerOpen] = useState(false);
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [newModel, setNewModel] = useState<string>(() => seedModel ?? lastModel());
  const [newParams, setNewParams] = useState<ChatParams>({ ...DEFAULT_PARAMS });
  const [streamingId, setStreamingId] = useState<string | null>(null);
  const [startersDismissed, setStartersDismissed] = useState(
    () => localStorage.getItem(STARTERS_KEY) === "dismissed",
  );

  // Scroll lock: auto-follow the stream only while the user stays near
  // the bottom; a scroll-to-bottom pill appears once they scroll away.
  const [pinned, setPinned] = useState(true);

  const abortRef = useRef<AbortController | null>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  // When the first content token of the active stream arrived; drives
  // the live ~tok/s estimate.
  const streamStartRef = useRef<number | null>(null);

  const models = useQuery({
    ...queries.models(),
  });

  // Clear the ?model= seed from the URL once captured.
  useEffect(() => {
    if (seedModel) {
      void navigate({ to: "/chat", search: { model: undefined }, replace: true });
    }
  }, [seedModel, navigate]);

  // A new conversation opens on the model the reader chose last while the
  // catalog still routes it as a chat model, and otherwise on the first chat
  // model served by a provider whose operator credential is usable. Without
  // provider status (a locked endpoint, an early error) the plain catalog
  // order decides. The rule lives in modelFilter.
  const status = useQuery({
    ...queries.providerStatus(),
  });
  const authorMark = useAuthorMarks();
  useEffect(() => {
    if (!models.data?.length) return;
    // Wait for the credential picture; a status error ends the wait.
    if (status.isPending) return;
    const usable = usableProviderIDs(status.data?.providers ?? []);
    const chosen = defaultChatModel(newModel, models.data, usable);
    if (chosen && chosen !== newModel) setNewModel(chosen);
  }, [newModel, models.data, status.isPending, status.data]);

  const active = useMemo(
    () => conversations.find((conversation) => conversation.id === activeId) ?? null,
    [conversations, activeId],
  );

  const persist = useCallback((next: Conversation[]) => {
    setConversations(next);
    saveConversations(next);
  }, []);

  const updateConversation = useCallback(
    (id: string, mutate: (conversation: Conversation) => Conversation) => {
      setConversations((previous) => {
        const next = previous.map((conversation) =>
          conversation.id === id ? mutate(conversation) : conversation,
        );
        saveConversations(next);
        return next;
      });
    },
    [],
  );

  // Opening a thread always starts at the bottom.
  useEffect(() => {
    setPinned(true);
  }, [activeId]);

  // Follow the stream while pinned near the bottom.
  const activeMessages = active?.messages;
  useEffect(() => {
    const el = scrollRef.current;
    if (el && pinned) el.scrollTop = el.scrollHeight;
  }, [activeMessages, activeId, pinned]);

  const scrollToBottom = () => {
    const el = scrollRef.current;
    if (el) el.scrollTop = el.scrollHeight;
    setPinned(true);
  };

  const draftKey = activeId ?? "new";
  const draft = drafts[draftKey] ?? "";
  const setDraft = (value: string) =>
    setDrafts((previous) => ({ ...previous, [draftKey]: value }));

  const model = active ? active.model : newModel;
  // Readiness waits for the catalog and the credential picture, like the
  // default rule above. A status error leaves readiness unknown.
  const providers = status.data?.providers;
  const readiness =
    models.isPending || models.isError || status.isPending
      ? undefined
      : chatReadiness(model, models.data, providers);
  const params = active ? active.params : newParams;
  // A catalog with models but no provider that can answer a chat turn opens
  // on an empty state that leads to Providers, not on a composer whose first
  // send fails. Without provider status (a key that cannot read it), or when
  // the gateway could not read the shared credentials of a provider that
  // serves a chat model, the console cannot tell, so the composer stays.
  const noProvider =
    !models.isPending &&
    !status.isPending &&
    Boolean(models.data?.length) &&
    providers !== undefined &&
    servableChatModels(models.data ?? [], providers).length === 0 &&
    !chatProviderUnknown(models.data ?? [], providers);

  const setModel = (next: string) => {
    rememberModel(next);
    if (active) {
      updateConversation(active.id, (conversation) => ({
        ...conversation,
        model: next,
      }));
    } else {
      setNewModel(next);
    }
  };

  const setParams = (next: ChatParams) => {
    if (active) {
      updateConversation(active.id, (conversation) => ({
        ...conversation,
        params: next,
      }));
    } else {
      setNewParams(next);
    }
  };

  const toggleFavorite = (id: string) => {
    setFavorites((previous) => {
      const next = new Set(previous);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      saveFavorites(next);
      return next;
    });
  };

  const stop = () => {
    abortRef.current?.abort();
  };

  // generateTitle asks the conversation's model for a short name after
  // the first exchange. Fire-and-forget; the truncated prompt stands
  // until (and unless) it answers.
  const generateTitle = (conversation: Conversation, userText: string) => {
    completeChat({
      model: conversation.model,
      messages: [
        {
          role: "user",
          content: `Reply with a title of six words or fewer for a conversation that starts with this message. Reply with the title only.\n\n${userText.slice(0, 400)}`,
        },
      ],
      max_tokens: 24,
      temperature: 0.2,
    })
      .then((completion) => {
        const title = completion.choices?.[0]?.message?.content
          ?.replace(/^["'\s]+|["'\s.]+$/g, "")
          .trim();
        if (title) {
          updateConversation(conversation.id, (current) => ({
            ...current,
            title: truncateTitle(title),
          }));
        }
      })
      .catch(() => {
        // Keep the truncated first message as the title.
      });
  };

  // Compare mode (CM12): ephemeral fan-out across 2–4 models. A chosen
  // column collapses into a normal saved conversation via onContinue.
  const compare = useCompare({
    onContinue: (chosenModel, prompt, message) => {
      const conversation = newConversation(chosenModel, truncateTitle(prompt));
      conversation.params = { ...newParams };
      conversation.messages = [{ role: "user", content: prompt }, message];
      persist([conversation, ...conversations]);
      setActiveId(conversation.id);
      rememberModel(chosenModel);
      generateTitle(conversation, prompt);
    },
  });

  // A ?compare=true landing (the model page's Compare CTA) enters
  // compare mode once, seeded with the model from the same search.
  const seededCompareRef = useRef(false);
  useEffect(() => {
    if (!seedCompare || seededCompareRef.current || compare.active) return;
    seededCompareRef.current = true;
    compare.toggle(seedModel);
  }, [seedCompare, seedModel, compare]);

  const send = (text: string, attachments?: Attachment[]) => {
    if (streamingId || compare.streaming) return;
    setComposerFocus(true);
    if (compare.active) {
      compare.send(text, newParams);
      setDrafts((previous) => ({ ...previous, [draftKey]: "" }));
      return;
    }

    let conversation = active;
    if (!conversation) {
      conversation = newConversation(newModel, truncateTitle(text));
      conversation.params = { ...newParams };
      persist([conversation, ...conversations]);
      setActiveId(conversation.id);
      setNewParams({ ...DEFAULT_PARAMS });
    }
    setDrafts((previous) => ({ ...previous, [draftKey]: "" }));
    sendTo(conversation, text, attachments);
  };

  // sendTo streams one exchange into the given conversation snapshot.
  // send, retry, and edit all funnel through here; retry and edit pass
  // a snapshot whose messages were truncated at the redone turn.
  const sendTo = (
    conversation: Conversation,
    text: string,
    attachments?: Attachment[],
  ) => {
    const conversationId = conversation.id;
    const isFirstExchange = conversation.messages.length === 0;
    rememberModel(conversation.model);

    const userMessage: ChatMessage = {
      role: "user",
      content: text,
      ...(attachments?.length ? { attachments } : {}),
    };
    const placeholder: ChatMessage = { role: "assistant", content: "" };
    updateConversation(conversationId, (current) => ({
      ...current,
      messages: [...current.messages, userMessage, placeholder],
      updatedAt: Date.now(),
    }));
    setPinned(true);

    const body: Record<string, unknown> = {
      model: conversation.model,
      messages: [
        ...requestMessages(conversation),
        { role: "user", content: messageContent({ content: text, attachments }) },
      ],
    };
    if (conversation.params.temperature !== null) {
      body.temperature = conversation.params.temperature;
    }
    if (conversation.params.maxTokens !== null) {
      body.max_tokens = conversation.params.maxTokens;
    }
    // A stale effort (set while a reasoning model was selected) must not
    // reach a model that rejects the parameter.
    const effort = conversation.params.effort ?? "";
    const modelRecord = models.data?.find(
      (candidate) => candidate.id === conversation.model,
    );
    if (effort && supportsReasoning(modelRecord)) {
      body.reasoning_effort = effort;
    }
    const provider = providerPreferences(conversation.params);
    if (provider) body.provider = provider;

    const controller = new AbortController();
    abortRef.current = controller;
    setStreamingId(conversationId);

    const startedAt = performance.now();
    let firstTokenAt: number | undefined;
    let reasoningStartAt: number | undefined;
    let sawContent = false;
    streamStartRef.current = null;

    const patchLast = (mutate: (message: ChatMessage) => ChatMessage) => {
      updateConversation(conversationId, (current) => {
        const messages = [...current.messages];
        const last = messages[messages.length - 1];
        if (last?.role === "assistant") {
          messages[messages.length - 1] = mutate(last);
        }
        return { ...current, messages, updatedAt: Date.now() };
      });
    };

    streamChat(body, {
      signal: controller.signal,
      headers: requestHeaders(conversation.params),
      onDelta: (delta) => {
        const now = performance.now();
        if (firstTokenAt === undefined) firstTokenAt = now;
        if (!sawContent) {
          sawContent = true;
          streamStartRef.current = now;
          // The answer started: close out the reasoning stopwatch.
          if (reasoningStartAt !== undefined) {
            const reasoningMs = now - reasoningStartAt;
            patchLast((message) => ({ ...message, reasoningMs }));
          }
        }
        patchLast((message) => ({ ...message, content: message.content + delta }));
      },
      onReasoning: (delta) => {
        const now = performance.now();
        if (firstTokenAt === undefined) firstTokenAt = now;
        if (reasoningStartAt === undefined) reasoningStartAt = now;
        patchLast((message) => ({
          ...message,
          reasoning: (message.reasoning ?? "") + delta,
        }));
      },
    })
      .then((meta) => {
        const latencyMs = performance.now() - startedAt;
        const stats = statsFromUsage(
          meta.usage,
          {
            ttftMs:
              firstTokenAt === undefined
                ? undefined
                : firstTokenAt - startedAt,
            latencyMs,
          },
          meta,
        );
        // A reasoning-only completion never hit the onDelta stopwatch.
        const reasoningMs =
          reasoningStartAt !== undefined && !sawContent
            ? performance.now() - reasoningStartAt
            : undefined;
        patchLast((message) => ({
          ...message,
          model: meta.model || undefined,
          stats,
          ...(reasoningMs !== undefined ? { reasoningMs } : {}),
          ...(meta.media.length > 0 ? { generated: meta.media } : {}),
        }));
        if (isFirstExchange) {
          const current = { ...conversation, id: conversationId };
          generateTitle(current, text);
        }
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) {
          if (sawContent || reasoningStartAt !== undefined) {
            // Keep partial output (content or reasoning) marked stopped.
            const reasoningMs =
              reasoningStartAt !== undefined && !sawContent
                ? performance.now() - reasoningStartAt
                : undefined;
            patchLast((message) => ({
              ...message,
              stopped: true,
              ...(reasoningMs !== undefined ? { reasoningMs } : {}),
            }));
          } else {
            // Nothing arrived; drop the empty placeholder.
            updateConversation(conversationId, (current) => ({
              ...current,
              messages: current.messages.filter(
                (message, index) =>
                  !(index === current.messages.length - 1 &&
                    message.role === "assistant" &&
                    !message.content &&
                    !message.reasoning),
              ),
            }));
          }
          return;
        }
        patchLast((message) => ({
          ...message,
          content: errorText(error),
          error: true,
        }));
      })
      .finally(() => {
        if (abortRef.current === controller) abortRef.current = null;
        setStreamingId((current) => (current === conversationId ? null : current));
      });
  };

  // retry redoes the exchange that produced the assistant turn at
  // `index`, optionally on a different model. The turn (and everything
  // after it) is replaced.
  const retry = (index: number, modelOverride?: string) => {
    if (!active || streamingId) return;
    const prior = active.messages[index - 1];
    if (!prior || prior.role !== "user") return;
    const truncated = active.messages.slice(0, index - 1);
    const nextModel = modelOverride ?? active.model;
    updateConversation(active.id, (conversation) => ({
      ...conversation,
      messages: truncated,
      model: nextModel,
    }));
    sendTo(
      { ...active, messages: truncated, model: nextModel },
      prior.content,
      turnAttachments(prior),
    );
  };

  // editMessage resends a revised user turn; the conversation is
  // truncated at that turn.
  const editMessage = (index: number, text: string) => {
    if (!active || streamingId) return;
    // An edit revises the text; the turn's attachments carry over.
    const prior = active.messages[index];
    const attachments = prior ? turnAttachments(prior) : [];
    const truncated = active.messages.slice(0, index);
    updateConversation(active.id, (conversation) => ({
      ...conversation,
      messages: truncated,
    }));
    sendTo({ ...active, messages: truncated }, text, attachments);
  };

  // Retry-with-model options: the thread's model first, then favorites.
  const retryOptions = useMemo(
    () => [...new Set([model, ...favorites])].filter(Boolean),
    [model, favorites],
  );

  const dismissStarters = () => {
    localStorage.setItem(STARTERS_KEY, "dismissed");
    setStartersDismissed(true);
  };

  // A failed models read leaves the picker with nothing to choose. The page
  // states the failure above the composer, so the reader sees it without
  // opening the picker.
  const composer = (
    <>
      {models.isError && (
        <div className="mb-2">
          <QueryError
            variant="inline"
            what="models"
            error={models.error}
            onRetry={() => void models.refetch()}
          />
        </div>
      )}
      <Composer
        draft={draft}
        onDraftChange={setDraft}
        onSend={send}
        streaming={
          compare.active
            ? compare.streaming
            : streamingId !== null && streamingId === (activeId ?? streamingId)
        }
        onStop={compare.active ? compare.stopAll : stop}
        compareActive={compare.active}
        compareModels={compare.models}
        onCompareToggle={() => {
          if (streamingId) return;
          setComposerFocus(true);
          if (!compare.active) setActiveId(null);
          compare.toggle(model);
        }}
        onCompareAdd={compare.add}
        onCompareRemove={compare.remove}
        model={model}
        onModelChange={setModel}
        favorites={favorites}
        onToggleFavorite={toggleFavorite}
        params={params}
        onParamsChange={setParams}
        pickerOpen={pickerOpen}
        onPickerOpenChange={setPickerOpen}
        autoFocus={composerFocus}
      />
    </>
  );

  const threadList = (
    <ThreadList
      conversations={conversations}
      activeId={activeId}
      onOpen={(id) => {
        compare.exit();
        setActiveId(id);
        setComposerFocus(true);
        setPickerOpen(false);
        if (small) setSidebarOpen(false);
      }}
      onNew={() => {
        compare.exit();
        setActiveId(null);
        setComposerFocus(true);
        if (small) setSidebarOpen(false);
      }}
      onTogglePin={(id) =>
        updateConversation(id, (conversation) => ({
          ...conversation,
          pinned: !conversation.pinned,
        }))
      }
      onRename={(id, title) =>
        updateConversation(id, (conversation) => ({ ...conversation, title }))
      }
      onDelete={(id) => {
        persist(conversations.filter((conversation) => conversation.id !== id));
        if (activeId === id) setActiveId(null);
      }}
    />
  );

  return (
    <div className="flex h-[calc(100vh-var(--app-banner,0px))] min-w-0">
      {small ? (
        <Sheet open={sidebarOpen} onOpenChange={setSidebarOpen}>
          <SheetContent
            side="left"
            aria-label="Conversations"
            showCloseButton={false}
            className="w-64 p-0"
          >
            {threadList}
          </SheetContent>
        </Sheet>
      ) : (
        sidebarOpen && threadList
      )}
      <div className="flex h-full min-w-0 flex-1 flex-col @container">
        {/* The title line of the chat. The page title takes the title step
            of every other page, and the line yields the catalog chip's width
            at its right end, where the shell floats the chip. */}
        <div className="flex h-12 shrink-0 items-center px-3">
          <div className="flex min-w-0 flex-1 items-center gap-2 pr-(--catalog-clearance)">
            <IconButton
              label={sidebarOpen ? "Hide conversations" : "Show conversations"}
              size="md"
              onClick={() => {
                setSidebarOpen((open) => {
                  if (!small) saveSidebarClosed(open);
                  return !open;
                });
              }}
            >
              {sidebarOpen ? (
                <PanelLeftClose aria-hidden="true" className="size-4" />
              ) : (
                <PanelLeftOpen aria-hidden="true" className="size-4" />
              )}
            </IconButton>
            <h1 className="shrink-0 text-lg font-semibold text-text-1">Chat</h1>
            {(compare.active || active) && (
              <p className="min-w-0 flex-1 truncate text-sm text-text-3">
                {compare.active ? "Compare models" : active?.title}
              </p>
            )}
          </div>
        </div>

        {compare.active ? (
          <>
            <CompareView
              compare={compare}
              models={models.data}
              providers={providers}
              ready={!models.isPending && !status.isPending}
            />
            <div className="relative mx-auto w-full max-w-[768px] px-4 pb-4">
              {composer}
            </div>
          </>
        ) : active ? (
          <>
            <div
              ref={scrollRef}
              onScroll={(event) => {
                const el = event.currentTarget;
                const nearBottom =
                  el.scrollHeight - el.scrollTop - el.clientHeight < 120;
                setPinned(nearBottom);
              }}
              className="min-h-0 flex-1 overflow-y-auto"
            >
              <div className="mx-auto flex max-w-[768px] flex-col gap-6 px-4 py-6">
                {active.messages.map((message, index) =>
                  message.role === "user" ? (
                    <UserMessage
                      key={index}
                      message={message}
                      onEdit={
                        streamingId
                          ? undefined
                          : (text) => editMessage(index, text)
                      }
                    />
                  ) : (
                    <AssistantMessage
                      key={index}
                      message={message}
                      streaming={
                        streamingId === active.id &&
                        index === active.messages.length - 1
                      }
                      liveStartedAt={streamStartRef.current ?? undefined}
                      modelRecord={models.data?.find(
                        (candidate) =>
                          candidate.id === (message.model ?? active.model),
                      )}
                      authorMark={authorMark}
                      retryModels={retryOptions}
                      onRetry={
                        streamingId
                          ? undefined
                          : (nextModel) => retry(index, nextModel)
                      }
                    />
                  ),
                )}
              </div>
            </div>
            <div className="relative mx-auto w-full max-w-[768px] px-4 pb-4">
              {!pinned && (
                <button
                  type="button"
                  onClick={scrollToBottom}
                  aria-label="Scroll to latest message"
                  className="absolute -top-10 left-1/2 z-10 flex -translate-x-1/2 items-center gap-1 rounded-full border border-border-2 bg-bg-panel px-3 py-1.5 text-xs text-text-2 shadow-md transition-colors duration-150 ease-standard hover:bg-bg-hover hover:text-text-1"
                >
                  <ArrowDown aria-hidden="true" className="size-3.5" />
                  Latest
                </button>
              )}
              {composer}
            </div>
          </>
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center px-4">
            <div className="w-full max-w-[768px] pb-24">
              <h2 className="mb-6 text-center text-lg font-semibold text-text-1">
                Try a model through this gateway
              </h2>
              {noProvider ? (
                <Empty
                  icon={PlugZap}
                  action={<PrimaryLink to="/providers">Open Providers</PrimaryLink>}
                >
                  No provider with a usable credential serves a chat model yet, so
                  nothing can answer a message.
                </Empty>
              ) : (
                composer
              )}
              {!noProvider && readiness && (
                <ReadinessNote readiness={readiness} className="mt-2" />
              )}
              {!noProvider && !startersDismissed && (
                <div className="mt-4">
                  <div className="mb-2 flex items-center justify-between">
                    <p className="text-xs font-medium text-text-3">
                      Starter prompts
                    </p>
                    <IconButton label="Dismiss starter prompts" size="xs" onClick={dismissStarters}>
                      <X aria-hidden="true" className="size-3.5" />
                    </IconButton>
                  </div>
                  <div className="grid grid-cols-1 gap-2 @2xl:grid-cols-2">
                    {STARTER_PROMPTS.map((prompt) => (
                      <button
                        key={prompt}
                        type="button"
                        onClick={() => send(prompt)}
                        disabled={!model}
                        className="rounded-md border border-border-1 px-3 py-2.5 text-left text-sm text-text-2 transition-colors duration-150 ease-standard hover:border-border-2 hover:bg-bg-hover hover:text-text-1 disabled:opacity-50 max-md:min-h-11"
                      >
                        {prompt}
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
