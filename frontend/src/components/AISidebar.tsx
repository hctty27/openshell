import { useEffect, useLayoutEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { BatchedTextBuffer } from "../features/performance/batchedTextBuffer";
import { ArrowDown, ChevronDown, History, LoaderCircle, Pin, PinOff, Plus, Server, Sparkles, Square } from "lucide-react";
import { api, errorText, listen } from "../bridge";
import type { AIConversation, AIMessage, AIProvider, AIStartResponse, AIContextStats, AITargetBinding, Tab } from "../types";
import AIModelPicker from "./AIModelPicker";
import AIDropdownSurface from "./AIDropdownSurface";
import AISendControl from "./AISendControl";
import AIContextIndicator from "./AIContextIndicator";
import AIHistoryPopover from "./AIHistoryPopover";
import { AI_RUNTIME_SETTINGS_CHANGED, defaultAIRuntimeSettings } from "./AIBehaviorSettings";
import type { AIRuntimeSettings } from "../types";
import { readAIExecutionMode, saveAIExecutionMode, type AIExecutionMode } from "../features/ai/executionModePreference";
import AITranscript from "./AITranscript";
import AIMarkdown from "./AIMarkdown";
import { splitThinkContent } from "../features/ai/thinkContent";
import { belongsToConversationScope } from "../features/ai/conversationScope";
import { AI_PROVIDERS_CHANGED } from "../features/ai/providerEvents";
import { readLastModel, saveLastModel } from "../features/ai/modelSelection";
import { resolveAIModelSelection } from "../features/ai/modelFallback";
import { collectPromptHistory, emptyPromptHistoryNavigation, navigatePromptHistory } from "../features/ai/promptHistory";
import { t } from "../i18n";
import { decodeAppError } from "../i18n/errors";
import { useTranslation } from "react-i18next";

const EMPTY_MESSAGES: AIMessage[] = [];
const EMPTY_CONVERSATIONS: AIConversation[] = [];

interface Props {
  tabs: Tab[];
  active?: Tab;
  pinned: boolean;
  isOpen: boolean;
  terminalAlternate?: boolean;
  terminalScopeId?: string;
  onTogglePin(): void;
  onOpenAISettings?(): void;
  onRunCommand?(command: string): void;
  onPendingApprovalChange?(pending: boolean): void;
}

interface Approval {
  taskId: string;
  approvalId: string;
  policy?: "model" | "write" | "python" | "unverified" | "dangerous" | "sensitive" | "opaque";
  command: string;
  reason: string;
  tabId: string;
  callId?: string;
  targetName?: string;
  tool?: string;
  diff?: { old: string; new: string };
  contentPreview?: string;
}

export default function AISidebar({ tabs, active, pinned, isOpen, terminalAlternate = false, terminalScopeId, onTogglePin, onOpenAISettings, onRunCommand, onPendingApprovalChange }: Props) {
  useTranslation("ai");
  const isTerminal = terminalScopeId !== undefined;
  const execution = isTerminal ? "terminal" : "independent";
  const lastModelRef = useRef(readLastModel());
  const [providers, setProviders] = useState<AIProvider[]>([]);
  const [conversations, setConversations] = useState<AIConversation[]>([]);
  const [conversationID, setConversationID] = useState("");
  const [providerID, setProviderID] = useState(lastModelRef.current.providerId);
  const [modelID, setModelID] = useState(lastModelRef.current.modelId);
  const [mode, setMode] = useState<AIExecutionMode>(() => readAIExecutionMode(isTerminal));
  const [targetIDs, setTargetIDs] = useState<string[]>([]);
  const [historySessionIDs, setHistorySessionIDs] = useState<string[]>([]);
  const [historyBindings, setHistoryBindings] = useState<AITargetBinding[]>([]);
  const [legacyHistoryNeedsRebind, setLegacyHistoryNeedsRebind] = useState(false);
  const [message, setMessage] = useState("");
  const [search, setSearch] = useState("");
  const [showHistory, setShowHistory] = useState(false);
  const [showTargets, setShowTargets] = useState(false);
  const [showScrollToBottom, setShowScrollToBottom] = useState(false);
  const historyTriggerRef = useRef<HTMLButtonElement>(null);
  const targetTriggerRef = useRef<HTMLButtonElement>(null);
  const targetMenuRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const onRunCommandRef = useRef(onRunCommand);
  onRunCommandRef.current = onRunCommand;
  const hasRunCommand = Boolean(onRunCommand);
  const stableRunCommand = useMemo(
    () => (hasRunCommand ? (command: string) => onRunCommandRef.current?.(command) : undefined),
    [hasRunCommand],
  );
  const promptNavigationRef = useRef(emptyPromptHistoryNavigation());
  const composingRef = useRef(false);
  const positionHistoryCaretRef = useRef(false);
  const resetPromptNavigation = () => {
    promptNavigationRef.current = emptyPromptHistoryNavigation();
    positionHistoryCaretRef.current = false;
  };
  const [running, setRunning] = useState<AIStartResponse | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const submittingRef = useRef(false);
  const pendingTaskEventsRef = useRef(new Map<string, {
    deltas: string[];
    reasonings: string[];
    states: Array<{ taskId: string; status: string; detail: string }>;
    approval?: Approval;
  }>());
  const [stream, setStream] = useState("");
  const [cancelledStream, setCancelledStream] = useState("");
  const [reasoningStream, setReasoningStream] = useState("");
  const [lastSubmittedPrompt, setLastSubmittedPrompt] = useState("");
  const streamRef = useRef("");
  const streamBatcher = useRef<BatchedTextBuffer | null>(null);
  const reasoningBatcher = useRef<BatchedTextBuffer | null>(null);
  const onPendingApprovalChangeRef = useRef(onPendingApprovalChange);
  onPendingApprovalChangeRef.current = onPendingApprovalChange;
  const clearStream = () => {
    streamBatcher.current?.clear();
    reasoningBatcher.current?.clear();
    streamRef.current = "";
    setStream("");
    setCancelledStream("");
    setReasoningStream("");
  };
  const [targetSelectionCustomized, setTargetSelectionCustomized] = useState(false);
  const [approval, setApproval] = useState<Approval | null>(null);
  const [approvalSubmitting, setApprovalSubmitting] = useState<string | null>(null);
  const approvalInFlight = useRef<string | null>(null);
  const [error, setError] = useState("");
  const [status, setStatus] = useState("");
  const [contextInfo, setContextInfo] = useState<AIContextStats | null>(null);
  const [contextLoading, setContextLoading] = useState(false);
  const modelSaveQueue = useRef<Promise<unknown>>(Promise.resolve());
  const [compacting, setCompacting] = useState(false);
  const [runtimeSettings, setRuntimeSettings] = useState<AIRuntimeSettings>(defaultAIRuntimeSettings);
  useEffect(() => {
    let active = true;
    const refresh = () => {
      if (typeof api.AIRuntimeSettings !== "function") return;
      void api.AIRuntimeSettings()
        .then(next => { if (active) setRuntimeSettings(next); })
        .catch(() => {});
    };
    refresh();
    window.addEventListener(AI_RUNTIME_SETTINGS_CHANGED, refresh);
    return () => {
      active = false;
      window.removeEventListener(AI_RUNTIME_SETTINGS_CHANGED, refresh);
    };
  }, []);
  const finishedTasks = useRef(new Set<string>());
  const activeTaskRef = useRef("");
  const currentConversationRef = useRef("");
  currentConversationRef.current = conversationID;
  const messagesRef = useRef<HTMLDivElement>(null);
  const followOutputRef = useRef(true);
  const changeMode = (next: AIExecutionMode) => {
    setMode(next);
    saveAIExecutionMode(isTerminal, next);
  };

  const applyTaskState = (event: { taskId: string; status: string; detail: string }) => {
    setStatus(event.status === "completed" ? "" :
      event.status === "running" ? "running" :
      (event.detail ? (decodeAppError(event.detail) ? errorText(event.detail) : event.detail) : "") ||
      (event.status === "cancelled" ? t("ai:taskCancelled") : t("ai:executionFailed")));
    if (event.status !== "running") {
      let preserved = "";
      if (event.status === "cancelled") {
        streamBatcher.current?.flush();
        preserved = streamRef.current;
      }
      finishedTasks.current.add(event.taskId);
      if (activeTaskRef.current === event.taskId) activeTaskRef.current = "";
      setRunning(old => old?.taskId === event.taskId ? null : old);
      clearStream();
      if (preserved) setCancelledStream(preserved);
      if (event.status === "completed") setLastSubmittedPrompt("");
      setApproval(old => old?.taskId === event.taskId ? null : old);
    }
  };

  const hasApproval = Boolean(approval);
  useEffect(() => {
    onPendingApprovalChangeRef.current?.(hasApproval);
  }, [hasApproval]);
  useEffect(() => () => {
    onPendingApprovalChangeRef.current?.(false);
  }, []);

  useEffect(() => {
    if (!isOpen) {
      setShowTargets(false);
      setShowHistory(false);
    }
  }, [isOpen]);

  const onMessagesScroll = () => {
    const node = messagesRef.current;
    if (!node || node.clientHeight === 0) return;
    // 用户向上查看旧消息时停止跟随；回到底部时自动恢复。
    const atBottom = node.scrollHeight - node.scrollTop - node.clientHeight <= 72;
    followOutputRef.current = atBottom;
    const shouldShow = !atBottom && node.scrollHeight - node.clientHeight > 120;
    setShowScrollToBottom(prev => (prev === shouldShow ? prev : shouldShow));
  };

  useLayoutEffect(() => {
    const textarea = textareaRef.current;
    if (!textarea) return;
    textarea.style.height = "auto";
    textarea.style.height = `${Math.min(148, Math.max(44, textarea.scrollHeight))}px`;
    if (positionHistoryCaretRef.current) {
      textarea.setSelectionRange(textarea.value.length, textarea.value.length);
      positionHistoryCaretRef.current = false;
    }
  }, [message]);

  useEffect(() => {
    // Older test fixtures may not expose the optional AI service methods.
    if (typeof api.AIProviders !== "function" || typeof api.AIConversations !== "function") return;
    let valid = true;
    Promise.all([api.AIProviders(), api.AIConversations()])
      .then(([p, c]) => {
        if (!valid) return;
        setProviders(p ?? []);
        setConversations((c ?? []).filter(item => belongsToConversationScope(item, terminalScopeId)));
      })
      .catch(e => { if (valid) setError(errorText(e)); });
    const refreshProviders = () => {
      void api.AIProviders().then(items => {
        if (valid) setProviders(items ?? []);
      }).catch(e => { if (valid) setError(errorText(e)); });
    };
    window.addEventListener(AI_PROVIDERS_CHANGED, refreshProviders);
    return () => {
      valid = false;
      window.removeEventListener(AI_PROVIDERS_CHANGED, refreshProviders);
    };
  }, [terminalScopeId]);

  useEffect(() => {
    const buffer = new BatchedTextBuffer(delta => {
      streamRef.current += delta;
      setStream(old => old + delta);
    });
    const reasoningBuffer = new BatchedTextBuffer(delta => setReasoningStream(old => old + delta));
    streamBatcher.current = buffer;
    reasoningBatcher.current = reasoningBuffer;
    const recordPending = (taskId: string) => {
      if (!taskId) return null;
      let bucket = pendingTaskEventsRef.current.get(taskId);
      if (!bucket) {
        if (pendingTaskEventsRef.current.size >= 20) {
          const oldest = pendingTaskEventsRef.current.keys().next().value;
          if (oldest !== undefined) pendingTaskEventsRef.current.delete(oldest);
        }
        bucket = { deltas: [], reasonings: [], states: [] };
        pendingTaskEventsRef.current.set(taskId, bucket);
      }
      return bucket;
    };
    const offConversation = listen("ai:conversation", (next: AIConversation) => {
      if (!belongsToConversationScope(next, terminalScopeId)) return;
      setConversations(old => [next, ...old.filter(item => item.id !== next.id)]
        .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt)));
      if (next.id === currentConversationRef.current) clearStream();
    });
    const offDelta = listen("ai:delta", (event: { taskId: string; text: string }) => {
      if (activeTaskRef.current && event.taskId === activeTaskRef.current) {
        buffer.append(event.text);
      } else if (submittingRef.current && !activeTaskRef.current && event.taskId) {
        recordPending(event.taskId)?.deltas.push(event.text);
      }
    });
    const offReasoning = listen("ai:reasoning", (event: { taskId: string; text: string }) => {
      if (activeTaskRef.current && event.taskId === activeTaskRef.current) {
        reasoningBuffer.append(event.text);
      } else if (submittingRef.current && !activeTaskRef.current && event.taskId) {
        recordPending(event.taskId)?.reasonings.push(event.text);
      }
    });
    const offState = listen("ai:state", (event: { taskId: string; status: string; detail: string }) => {
      if (activeTaskRef.current && event.taskId === activeTaskRef.current) {
        applyTaskState(event);
      } else if (submittingRef.current && !activeTaskRef.current && event.taskId) {
        recordPending(event.taskId)?.states.push(event);
      }
    });
    const offContext = listen("ai:context", (event: {conversationId: string; status: string; context?: AIContextStats}) => {
      if (event.conversationId !== currentConversationRef.current) return;
      setCompacting(event.status === "compacting");
      if (event.context) {
        setContextInfo(event.context);
        setContextLoading(false);
      }
    });
    const offApproval = listen("ai:approval", (event: Approval) => {
      if (activeTaskRef.current && event.taskId === activeTaskRef.current) {
        setApproval(event);
      } else if (submittingRef.current && !activeTaskRef.current && event.taskId) {
        const bucket = recordPending(event.taskId);
        if (bucket) bucket.approval = event;
      }
    });
    return () => {
      offConversation(); offDelta(); offReasoning(); offState(); offApproval(); offContext();
      buffer.dispose();
      reasoningBuffer.dispose();
      if (streamBatcher.current === buffer) streamBatcher.current = null;
      if (reasoningBatcher.current === reasoningBuffer) reasoningBatcher.current = null;
    };
  }, [terminalScopeId]);

  const connected = tabs.filter(tab => tab.status === "connected" && tab.ref && (!isTerminal || tab.id === active?.id));
  useEffect(() => {
    if (!connected.length) setShowTargets(false);
  }, [connected.length]);
  const requiredID = active?.status === "connected" ? active.id : "";
  // Restore logical session selections against live tabs, never stale connection references.
  const matchesHistoryTarget = (tab: Tab, sessionID: string) => {
    if (tab.session.id !== sessionID) return false;
    const binding = historyBindings.find(saved => saved.sessionId === sessionID);
    if (!binding) return true;
    return tab.session.host === binding.host
      && tab.session.port === binding.port
      && tab.session.username === binding.username;
  };
  const restoredTabIDs = historySessionIDs.flatMap(sessionID => {
    if (legacyHistoryNeedsRebind) return [];
    const matched = connected.filter(tab => matchesHistoryTarget(tab, sessionID));
    const preferred = matched.find(tab => tab.id === requiredID) ?? matched[0];
    return preferred ? [preferred.id] : [];
  });
  const unavailableSessionIDs = historySessionIDs.filter(sessionID =>
    !connected.some(tab => matchesHistoryTarget(tab, sessionID))
  );
  const hasExplicitOrBoundTargets = targetSelectionCustomized || historySessionIDs.length > 0 || targetIDs.length > 0;
  const targetSet = isTerminal
    ? new Set(requiredID ? [requiredID] : [])
    : hasExplicitOrBoundTargets
      ? new Set([...targetIDs, ...restoredTabIDs])
      : new Set(requiredID ? [requiredID] : []);
  const targets = connected.filter(tab => targetSet.has(tab.id));
  const primaryTarget = targets.find(tab => tab.id === requiredID) ?? targets[0];
  const emptyTargetLabel = connected.length ? t("ai:noSelectedSessions") : t("ai:noConnectedSessions");
  const selectedTargetLabel = primaryTarget
    ? `${primaryTarget.session.name}${targets.length > 1 ? ` +${targets.length - 1}` : ""}`
    : emptyTargetLabel;
  const selectedTargetTitle = `${t("ai:sessionsLabel")}${targets.map(tab => tab.session.name).join("、") || emptyTargetLabel}`;
  const terminalSingleTarget = Boolean(
    active?.ref && targets.length === 1 &&
    targets[0]?.ref?.tabId === active.ref.tabId &&
    targets[0]?.ref?.generation === active.ref.generation,
  );
  const terminalAvailable = terminalSingleTarget && !terminalAlternate;
  const resolvedSelection = resolveAIModelSelection(
    providers,
    { providerId: providerID, modelId: modelID },
    lastModelRef.current,
  );
  const provider = providers.find(item => item.id === resolvedSelection?.providerId);
  const model = provider?.models.find(item => item.id === resolvedSelection?.modelId);
  const current = conversations.find(item => item.id === conversationID && belongsToConversationScope(item, terminalScopeId));

  useEffect(() => {
    if (!resolvedSelection || (providerID === resolvedSelection.providerId && modelID === resolvedSelection.modelId)) return;
    setProviderID(resolvedSelection.providerId);
    setModelID(resolvedSelection.modelId);
    lastModelRef.current = resolvedSelection;
    saveLastModel(resolvedSelection);
  }, [providerID, modelID, resolvedSelection?.providerId, resolvedSelection?.modelId]);

  useEffect(() => {
    if (!conversationID || !current || !provider || !model) return;
    if (current.providerId === provider.id && current.modelId === model.id) return;
    const conversationId = conversationID;
    const nextProviderId = provider.id;
    const nextModelId = model.id;
    modelSaveQueue.current = modelSaveQueue.current
      .catch(() => {})
      .then(() => api.AISetConversationModel(conversationId, nextProviderId, nextModelId))
      .catch(error => {
        if (currentConversationRef.current === conversationId) setError(errorText(error));
      });
  }, [conversationID, current?.providerId, current?.modelId, provider?.id, model?.id]);
  const emptyContextStats: AIContextStats = {
    window: model?.contextWindow || 32768,
    estimatedTokens: 0,
    lastPromptTokens: 0,
    compactionCount: 0,
    isEstimate: true,
  };
  useEffect(() => {
    if (!conversationID || !provider?.id || !model?.id || typeof api.AIContext !== "function") {
      setContextInfo(null);
      setContextLoading(false);
      return;
    }
    let active = true;
    setContextInfo(null);
    setContextLoading(true);
    void api.AIContext(conversationID, provider.id, model.id)
      .then(result => { if (active) setContextInfo(result); })
      .catch(() => { if (active) setContextInfo(null); })
      .finally(() => { if (active) setContextLoading(false); });
    return () => { active = false; };
  }, [conversationID, provider?.id, model?.id, current?.messages.length, current?.compactionCount]);
  const compactHistory = async () => {
    if (!conversationID || running || submitting || compacting) return;
    setError("");
    setCompacting(true);
    try {
      await api.AICompactConversation(conversationID);
      if (provider && model) setContextInfo(await api.AIContext(conversationID, provider.id, model.id));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setCompacting(false);
    }
  };
  useLayoutEffect(() => {
    const node = messagesRef.current;
    if (!isOpen || !node || !followOutputRef.current || node.clientHeight === 0) return;
    node.scrollTop = node.scrollHeight;
  }, [isOpen, conversationID, current?.messages, stream, cancelledStream, reasoningStream, status, error, approval]);
  const filteredHistory = useMemo(() => {
    if (!showHistory) return EMPTY_CONVERSATIONS;
    const scoped = conversations.filter(item => belongsToConversationScope(item, terminalScopeId));
    const needle = search.trim().toLowerCase();
    if (!needle) return scoped;
    return scoped.filter(item =>
      item.title.toLowerCase().includes(needle) ||
      item.targetNames.some(name => name.toLowerCase().includes(needle)) ||
      item.messages.some(m => m.content.toLowerCase().includes(needle)),
    );
  }, [showHistory, conversations, terminalScopeId, search]);
  useEffect(() => {
    if (!showTargets) return;
    const firstAvailable = targetMenuRef.current?.querySelector<HTMLInputElement>("input[type=checkbox]:not(:disabled)");
    firstAvailable?.focus();
  }, [showTargets]);

  const onTargetsKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      setShowTargets(false);
      targetTriggerRef.current?.focus();
      return;
    }
    if (!["ArrowDown", "ArrowUp", "Home", "End", "Enter"].includes(event.key)) return;
    const inputs = Array.from(event.currentTarget.querySelectorAll<HTMLInputElement>('input[type="checkbox"]:not(:disabled)'));
    if (!inputs.length) return;
    const current = inputs.indexOf(document.activeElement as HTMLInputElement);
    if (event.key === "Enter") {
      if (current >= 0) {
        event.preventDefault();
        inputs[current].click();
      }
      return;
    }
    event.preventDefault();
    const next = event.key === "Home" ? 0 : event.key === "End" ? inputs.length - 1 :
      (current + (event.key === "ArrowDown" ? 1 : -1) + inputs.length) % inputs.length;
    inputs[next]?.focus();
  };

  const toggleTarget = (id: string) => {
    if (isTerminal) return;
    const sessionID = connected.find(tab => tab.id === id)?.session.id;
    const wasSelected = targetSet.has(id);
    const nextTargetIDs = wasSelected
      ? Array.from(targetSet).filter(selected => selected !== id)
      : [...Array.from(targetSet), id];
    setTargetIDs(nextTargetIDs);
    setTargetSelectionCustomized(true);
    if (wasSelected && sessionID) {
      setHistorySessionIDs(old => old.filter(saved => saved !== sessionID));
      setHistoryBindings(old => old.filter(saved => saved.sessionId !== sessionID));
    }
  };
  const selectConversation = (item: AIConversation) => {
    if (running || submitting) return;
    resetPromptNavigation();
    followOutputRef.current = true;
    setShowScrollToBottom(false);
    setTargetIDs([]);
    setTargetSelectionCustomized(false);
    const bindings = item.targetBindings ?? [];
    setHistoryBindings(bindings);
    setHistorySessionIDs(bindings.length ? bindings.map(saved => saved.sessionId) : (item.targetSessionIds ?? []));
    setLegacyHistoryNeedsRebind(item.targetNames.length > 0 && bindings.length === 0);
    activeTaskRef.current = "";
    setContextInfo(null);
    setContextLoading(true);
    setConversationID(item.id);
    setProviderID(item.providerId);
    setModelID(item.modelId);
    setMode(item.mode);
    setShowHistory(false);
    setShowTargets(false);
    clearStream();
    setLastSubmittedPrompt("");
    setStatus("");
    setError("");
  };
  const newConversation = () => {
    if (running || submitting) return;
    resetPromptNavigation();
    followOutputRef.current = true;
    setShowScrollToBottom(false);
    setTargetIDs([]);
    setTargetSelectionCustomized(false);
    setHistorySessionIDs([]);
    setHistoryBindings([]);
    setLegacyHistoryNeedsRebind(false);
    activeTaskRef.current = "";
    setContextInfo(null);
    setContextLoading(false);
    setConversationID("");
    setProviderID(lastModelRef.current.providerId);
    setModelID(lastModelRef.current.modelId);
    setMessage("");
    clearStream();
    setLastSubmittedPrompt("");
    setStatus("");
    setError("");
    setShowHistory(false);
    setShowTargets(false);
  };
  const chooseModel = (nextProviderID: string, nextModelID: string) => {
    setContextInfo(null);
    setContextLoading(Boolean(conversationID));
    setProviderID(nextProviderID);
    setModelID(nextModelID);
    const selected = { providerId: nextProviderID, modelId: nextModelID };
    lastModelRef.current = selected;
    saveLastModel(selected);
  };
  const removeHistory = async (id: string) => {
    try {
      await api.AIDeleteConversation(id);
      setConversations(old => old.filter(c => c.id !== id));
      if (conversationID === id) {
        resetPromptNavigation();
        setConversationID("");
      }
    } catch (e) { setError(errorText(e)); }
  };
  const onComposeKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    const composing = composingRef.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229;
    if (event.key === "ArrowUp" || event.key === "ArrowDown") {
      if (!composing && !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey) {
        const textarea = event.currentTarget;
        const browsing = promptNavigationRef.current.index !== -1;
        const singleLine = !textarea.value.includes("\n");
        const atBoundary = singleLine || (event.key === "ArrowUp"
          ? textarea.selectionStart === 0
          : textarea.selectionEnd === textarea.value.length);
        if (textarea.selectionStart === textarea.selectionEnd && (browsing || atBoundary)) {
          const next = navigatePromptHistory(
            promptNavigationRef.current,
            event.key === "ArrowUp" ? "up" : "down",
            message,
            () => collectPromptHistory(conversations, conversationID, terminalScopeId),
          );
          if (next || browsing) event.preventDefault();
          if (next) {
            promptNavigationRef.current = next.navigation;
            if (next.message === message) {
              textarea.setSelectionRange(next.message.length, next.message.length);
            } else {
              positionHistoryCaretRef.current = true;
              setMessage(next.message);
            }
          }
          return;
        }
      } else {
        resetPromptNavigation();
      }
    } else if (["ArrowLeft", "ArrowRight", "Home", "End", "PageUp", "PageDown"].includes(event.key)) {
      resetPromptNavigation();
    }
    if (event.key === "Enter" && !event.shiftKey && !composing) {
      event.preventDefault();
      event.currentTarget.form?.requestSubmit();
    }
  };

  const decideApproval = async (request: Approval, approved: boolean) => {
    if (approvalInFlight.current !== null) return;
    approvalInFlight.current = request.approvalId;
    setApprovalSubmitting(request.approvalId);
    setError("");
    try {
      await api.AIApprove(request.approvalId, approved);
      setApproval(current => current?.approvalId === request.approvalId ? null : current);
    } catch (err) {
      setError(errorText(err));
    } finally {
      approvalInFlight.current = null;
      setApprovalSubmitting(null);
    }
  };

  const canSendContext = Boolean(provider && model && targets.length && !unavailableSessionIDs.length &&
    !legacyHistoryNeedsRebind && !submitting && !running && (!isTerminal || terminalAvailable));

  const submitPromptText = async (text: string, clearInput: boolean) => {
    if (!text || !canSendContext || !provider || !model) return;
    const submittedTabs = targets;
    setLastSubmittedPrompt(text);
    setShowHistory(false);
    setShowTargets(false);
    followOutputRef.current = true;
    setShowScrollToBottom(false);
    setError("");
    setStatus("running");
    clearStream();
    pendingTaskEventsRef.current.clear();
    submittingRef.current = true;
    setSubmitting(true);
    try {
      await modelSaveQueue.current;
      const started = await api.AIStart({
        conversationId: conversationID, providerId: provider.id, modelId: model.id,
        mode, execution, scopeId: terminalScopeId ?? "", text, targets: submittedTabs.map(tab => tab.ref!),
      });
      if (!isTerminal) {
        setTargetIDs(submittedTabs.map(tab => tab.id));
        setHistorySessionIDs(Array.from(new Set(submittedTabs.map(tab => tab.session.id))));
        setHistoryBindings(submittedTabs.map(tab => ({
          sessionId: tab.session.id,
          name: tab.session.name,
          host: tab.session.host,
          port: tab.session.port,
          username: tab.session.username,
        })));
        setTargetSelectionCustomized(true);
      }
      submittingRef.current = false;
      activeTaskRef.current = started.taskId;
      currentConversationRef.current = started.conversationId;
      setConversationID(started.conversationId);
      if (clearInput) {
        resetPromptNavigation();
        setMessage("");
      }
      const buffered = pendingTaskEventsRef.current.get(started.taskId);
      pendingTaskEventsRef.current.clear();
      let terminalState: { taskId: string; status: string; detail: string } | undefined;
      if (buffered) {
        for (let i = buffered.states.length - 1; i >= 0; i--) {
          if (buffered.states[i].status !== "running") {
            terminalState = buffered.states[i];
            break;
          }
        }
      }
      if (terminalState) {
        if (terminalState.status === "cancelled" && buffered) {
          for (const chunk of buffered.deltas) streamBatcher.current?.append(chunk);
        }
        applyTaskState(terminalState);
      } else if (!finishedTasks.current.has(started.taskId)) {
        setRunning(started);
        if (buffered) {
          for (const chunk of buffered.reasonings) reasoningBatcher.current?.append(chunk);
          for (const chunk of buffered.deltas) streamBatcher.current?.append(chunk);
          if (buffered.approval) setApproval(buffered.approval);
          for (const st of buffered.states) {
            if (st.status === "running") applyTaskState(st);
          }
        }
      }
    } catch (e) {
      submittingRef.current = false;
      pendingTaskEventsRef.current.clear();
      setError(errorText(e));
      setStatus("");
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    await submitPromptText(message.trim(), true);
  };
  const taskBusy = Boolean(running) || submitting || status === "running";
  const showRetryButton = Boolean(!taskBusy && !approval && lastSubmittedPrompt && (error || (status && status !== "running")));
  const liveSplit = useMemo(() => splitThinkContent(stream, reasoningStream), [stream, reasoningStream]);
  const cancelledSplit = useMemo(
    () => (!stream && cancelledStream ? splitThinkContent(cancelledStream) : null),
    [stream, cancelledStream],
  );

  return (
    <aside id={isTerminal ? undefined : "global-ai-panel"} className="ai-panel"
      aria-label={t(isTerminal ? "ai:terminalAssistant" : "ai:assistant")} aria-hidden={!isOpen}>
      <header className={`ai-header panel-header${isTerminal ? " workspace-panel-header" : ""}`}>
        <strong className="panel-header-title" title={isTerminal ? `${active?.session.name ?? ""} · ${active?.session.username ?? ""}@${active?.session.host ?? ""}` : undefined}>{isTerminal ? <span className="workspace-panel-dot" aria-hidden="true" /> : <Sparkles size={15} />}<span>{t(isTerminal ? "ai:terminalAssistant" : "ai:assistant")}</span></strong>
        <div className="ai-header-actions panel-header-actions">
          <AIContextIndicator
            stats={conversationID ? contextInfo : emptyContextStats}
            loading={!!conversationID && contextLoading}
            unavailable={!!conversationID && !contextLoading && !contextInfo}
            compacting={compacting} disabled={!conversationID || !contextInfo || !!running || submitting}
             disabledReason={!conversationID ? t("ai:contextNoHistory") : t("ai:contextCompactBusy")}
            autoCompact={runtimeSettings.autoCompact} compactThreshold={runtimeSettings.compactThreshold}
            historyOpen={showHistory} panelOpen={isOpen} onOpen={() => { setShowHistory(false); setShowTargets(false); }}
            onCompact={() => void compactHistory()} />
          <button type="button" ref={historyTriggerRef}
            title={t(isTerminal ? "ai:terminalConversations" : "ai:allConversations")}
            aria-label={t(isTerminal ? "ai:terminalConversations" : "ai:allConversations")}
            aria-haspopup="dialog" aria-expanded={showHistory}
            disabled={!!running || submitting}
            onClick={() => {
              if (!showHistory) {
                setSearch("");
                setShowTargets(false);
              }
              setShowHistory(!showHistory);
            }}>
            <History size={15} />
          </button>
          <button type="button" title={t("ai:newConversation")} aria-label={t("ai:newConversation")} onClick={newConversation} disabled={!!running || submitting}><Plus size={15} /></button>
          {!isTerminal && (
            <button type="button" className="sidebar-pin-toggle" aria-pressed={pinned}
              title={t(pinned ? "ai:autoHideSidebar" : "ai:pinSidebar")}
              aria-label={t(pinned ? "ai:autoHideSidebar" : "ai:pinSidebar")} onClick={onTogglePin}>
              {pinned ? <Pin size={15} /> : <PinOff size={15} />}
            </button>
          )}
        </div>
      </header>

      <>
          {showHistory && <AIHistoryPopover
            items={filteredHistory} selectedID={conversationID} query={search} onQueryChange={setSearch}
            title={t(isTerminal ? "ai:terminalConversations" : "ai:allConversations")}
            searchPlaceholder={t(isTerminal ? "ai:searchTerminalConversations" : "ai:searchConversations")}
            terminal={isTerminal} triggerRef={historyTriggerRef}
            onSelect={selectConversation} onDelete={id => void removeHistory(id)}
            onClose={() => setShowHistory(false)} />}
          {isTerminal && (terminalAlternate || !terminalSingleTarget) && (
            <div className="ai-session-warning ai-execution-warning" role="status">
              {terminalAlternate
                ? t("ai:interactiveProgram")
                : (active?.status !== "connected" || !active?.ref)
                  ? t("ai:terminalDisconnected")
                  : t("ai:terminalOnlyOne")}
            </div>
          )}
          {legacyHistoryNeedsRebind && (
            <div className="ai-session-warning" role="status">
              {t("ai:legacyWarningBefore")}
              <button type="button" onClick={() => {
                setHistorySessionIDs([]);
                setHistoryBindings([]);
                setLegacyHistoryNeedsRebind(false);
              }}>{t("ai:legacyUseSelected")}</button>
              {t("ai:legacyWarningAfter")}
            </div>
          )}
          {!legacyHistoryNeedsRebind && unavailableSessionIDs.length > 0 && (
            <div className="ai-session-warning" role="status">
              {t("ai:unavailableHistoryBefore", { count: unavailableSessionIDs.length })}
              <button type="button" onClick={() => {
                setHistorySessionIDs(old => old.filter(id => !unavailableSessionIDs.includes(id)));
                setHistoryBindings(old => old.filter(binding => !unavailableSessionIDs.includes(binding.sessionId)));
              }}>{t("ai:ignoreUnmatchedTargets")}</button>
              {t("ai:unavailableHistoryAfter")}
            </div>
          )}
          <div className="ai-messages-wrap">
          <div className="ai-messages" ref={messagesRef} onScroll={onMessagesScroll}>
            {!current?.messages.length && !liveSplit.answer && !liveSplit.thinking && !cancelledStream && <div className="ai-welcome"><Sparkles size={26}/><h3>{t("ai:welcomeTitle")}</h3><p>{t("ai:welcomeDescription")}</p></div>}
            <AITranscript key={current?.id ?? ""} messages={current?.messages ?? EMPTY_MESSAGES} awaitingCallId={approval?.callId}
              taskActive={!!running && running.conversationId === current?.id}
              execution={current?.execution === "terminal" ? "terminal" : "independent"}
              onRunCommand={stableRunCommand} />
            {liveSplit.thinking && (
              <details className="ai-reasoning ai-reasoning--live" open>
                <summary>{t(liveSplit.thinkingInProgress || (reasoningStream && !liveSplit.answer) ? "ai:thinking" : "ai:thoughtProcess")}</summary>
                <pre>{liveSplit.thinking}</pre>
              </details>
            )}
            {liveSplit.answer && (
              <div className="ai-message ai-message--assistant ai-message--stream">
                <AIMarkdown content={liveSplit.answer} streaming onRunCommand={stableRunCommand} />
              </div>
            )}
            {cancelledSplit && (
              <>
                {cancelledSplit.thinking && (
                  <details className="ai-reasoning ai-reasoning--history">
                    <summary>{t("ai:thoughtProcess")}</summary>
                    <pre>{cancelledSplit.thinking}</pre>
                  </details>
                )}
                {cancelledSplit.answer && (
                  <div className="ai-message ai-message--assistant ai-message--cancelled">
                    <p className="ai-message-cancelled-note">{t("ai:partialResponseCancelled")}</p>
                    <AIMarkdown content={cancelledSplit.answer} onRunCommand={stableRunCommand} />
                  </div>
                )}
                {!cancelledSplit.answer && cancelledSplit.thinking && (
                  <p className="ai-message-cancelled-note">{t("ai:partialResponseCancelled")}</p>
                )}
              </>
            )}
            {approval && (
              <div className="ai-approval">
                <strong>{t("ai:approvalTitle")}</strong>
                {approval.targetName && <span className="ai-approval-target">{t("ai:approvalTarget", { name: approval.targetName })}</span>}
                {approval.policy && approval.policy !== "model" && (
                  <p className="ai-approval-policy">{t(({
                    write: "ai:approvalPolicy_write",
                    python: "ai:approvalPolicy_python",
                    unverified: "ai:approvalPolicy_unverified",
                    dangerous: "ai:approvalPolicy_dangerous",
                    sensitive: "ai:approvalPolicy_sensitive",
                    opaque: "ai:approvalPolicy_opaque",
                  } as const)[approval.policy])}</p>
                )}
                {(approval.reason || !approval.policy || approval.policy === "model") &&
                  <p>{approval.reason || t("ai:approvalReason")}</p>}
                <pre>{approval.command}</pre>
                {approval.diff && (
                  <div className="ai-approval-diff">
                    <div>
                      <span className="ai-approval-diff-label">{t("ai:approvalDiffOld")}</span>
                      <pre className="ai-approval-diff-old">{approval.diff.old}</pre>
                    </div>
                    <div>
                      <span className="ai-approval-diff-label">{t("ai:approvalDiffNew")}</span>
                      <pre className="ai-approval-diff-new">{approval.diff.new}</pre>
                    </div>
                  </div>
                )}
                {!approval.diff && approval.contentPreview && (
                  <div className="ai-approval-preview">
                    <span className="ai-approval-diff-label">{t("ai:approvalContentPreview")}</span>
                    <pre>{approval.contentPreview}</pre>
                  </div>
                )}
                <div className="ai-approval-actions"><button disabled={approvalSubmitting !== null} onClick={() => void decideApproval(approval, false)}>{t("ai:reject")}</button>
                  <button className="ai-primary" disabled={approvalSubmitting !== null} onClick={() => void decideApproval(approval, true)}>{t(approvalSubmitting === approval.approvalId ? "ai:submittingApproval" : "ai:allowExecution")}</button></div>
              </div>
            )}
            {(status || showRetryButton) && (
              <div className="ai-status-row">
                {status && <p className={`ai-status ${taskBusy ? "" : "ai-status--error"}`}>
                  {taskBusy && !approval && <LoaderCircle size={13} className="spin" />} {status === "running" ? t(approval ? "ai:awaitingApproval" : "ai:running") : decodeAppError(status) ? errorText(status) : status}
                </p>}
                {showRetryButton && (
                  <button type="button" className="ai-retry-button" disabled={!canSendContext}
                    onClick={() => void submitPromptText(lastSubmittedPrompt, false)}>{t("ai:retryLastPrompt")}</button>
                )}
              </div>
            )}
            {error && <p className="ai-error" role="alert">{error}</p>}
          </div>
          {showScrollToBottom && (
            <button
              type="button"
              className="ai-scroll-bottom"
              aria-label={t("ai:jumpToBottom")}
              onClick={() => {
                followOutputRef.current = true;
                setShowScrollToBottom(false);
                if (messagesRef.current) messagesRef.current.scrollTop = messagesRef.current.scrollHeight;
              }}
            >
              <ArrowDown size={13} aria-hidden="true" />
              <span>{t("ai:jumpToBottom")}</span>
            </button>
          )}
          </div>
          <form className="ai-compose" onSubmit={submit}>
            <div className="ai-compose-box">
              <textarea ref={textareaRef} value={message} onChange={e => { resetPromptNavigation(); setMessage(e.target.value); }} rows={2}
                placeholder={t("ai:messagePlaceholder")}
                onCompositionStart={() => { composingRef.current = true; }}
                onCompositionEnd={() => { composingRef.current = false; }}
                onClick={resetPromptNavigation}
                onKeyDown={onComposeKeyDown}/>
              <div className="ai-compose-actions">
                <div className={"ai-compose-config" + (!isTerminal ? " ai-compose-config--with-target" : "")}>
                  <AIModelPicker providers={providers}
                    providerID={provider?.id ?? providerID} modelID={model?.id ?? modelID}
                    onChange={chooseModel} onConfigure={onOpenAISettings} disabled={submitting || !!running}
                    panelOpen={isOpen} />
                  {!isTerminal && (
                    <div className="ai-selector ai-compose-target">
              <button ref={targetTriggerRef} type="button" className="ai-selector-button"
                aria-disabled={!connected.length}
                onClick={() => {
                  if (connected.length) {
                    setShowHistory(false);
                    setShowTargets(value => !value);
                  }
                }}
                  onKeyDown={event => {
                    if (!connected.length) return;
                    if (event.key === "Escape" && showTargets) {
                      event.preventDefault();
                      event.stopPropagation();
                      setShowTargets(false);
                    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
                      event.preventDefault();
                      setShowHistory(false);
                      setShowTargets(true);
                    }
                  }}
                aria-expanded={connected.length > 0 && showTargets}
                title={connected.length ? selectedTargetTitle : t("ai:connectSshFirst")} aria-label={selectedTargetTitle}>
                <Server size={13} aria-hidden="true" />
                <span className="ai-selector-label">{selectedTargetLabel}</span>
                {connected.length > 0 && <ChevronDown size={13} aria-hidden="true" />}
              </button>
              <AIDropdownSurface open={showTargets && connected.length > 0} anchorRef={targetTriggerRef}
                onDismiss={() => setShowTargets(false)} align="end" matchAnchorWidth maxHeight={260}>
                <div ref={targetMenuRef} className="ai-target-menu" role="group" aria-label={t("ai:sessionsLabel")}
                  onKeyDown={onTargetsKeyDown}>
                  {connected.map(tab => (
                    <label key={tab.id}>
                      <input type="checkbox" checked={targetSet.has(tab.id)} onChange={() => toggleTarget(tab.id)} />
                      <span title={tab.session.name}>{tab.session.name}</span>
                    </label>
                  ))}
                </div>
              </AIDropdownSurface>
            </div>
                  )}
                </div>
                {running ? <button type="button" title={t("ai:stopTask")} aria-label={t("ai:stopTask")}
                    className="ai-stop-button" onClick={() => void api.AIStop(running.taskId)}><Square size={15} /></button> :
                  <AISendControl mode={mode} onModeChange={changeMode} modeDisabled={submitting} panelOpen={isOpen}
                    disabled={submitting || !provider || !model || !targets.length || legacyHistoryNeedsRebind ||
                      unavailableSessionIDs.length > 0 || !message.trim() ||
                      (isTerminal && !terminalAvailable)} />}

              </div>
            </div>
          </form>
      </>
    </aside>
  );
}
