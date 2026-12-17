import packageManifest from "../package.json";
import { message, renderMessage, type DisplayText } from "./i18n/message";
import { t as tr } from "./i18n";
import { useTranslation } from "react-i18next";
import { initializeI18n, i18n } from "./i18n";
import { normalizeLanguage, type Language } from "./i18n/languages";
import { useState, useEffect, useRef, type CSSProperties } from "react";
import {
  Terminal,
  Plus,
  X,
  RefreshCw,
  Unplug,
  ArrowRight,
  Server,
  ShieldCheck,
  Copy,
  LoaderCircle,
  AlertCircle,
  Check,
  FolderOpen,
  Search,
  Columns2,
  Rows2,
  Sparkles,
  Upload,
} from "lucide-react";
import { api, desktop, listen, errorText } from "./bridge";
import { decodeAppError } from "./i18n/errors";
import { normalizeTerminalTheme, resolveTerminalTheme } from "./terminalThemes";
import { reorderTabs } from "./features/sessions/tabOrder";
import { hasInterruptibleWork, isActiveRemoteSession, needsCloseConfirmation, sessionLabel } from "./features/sessions/closeProtection";
import WorkspaceTabStrip from "./components/WorkspaceTabStrip";
import type {
  Session,
  Group,
  AppState,
  Tab,
  Ref,
  HostChallenge,
  SessionRequest,
  Theme,
  QuickCommand,
  XshellImportPreview,
  ZmodemDownloadMode,
  ZmodemConflictPolicy,
  TerminalDropAction,
} from "./types";
import SessionTree from "./components/SessionTree";
import SessionPicker from "./components/SessionPicker";
import XshellImportDialog from "./components/XshellImportDialog";
import SettingsDialog from "./components/SettingsDialog";
import TerminalPane from "./components/TerminalPane";
import SFTPView from "./components/SFTPView";
import AISidebar from "./components/AISidebar";
import { assignTerminalHistoryScopes } from "./features/ai/terminalScope";
import WindowTitleBar from "./components/WindowTitleBar";
import ZmodemFilePicker from "./components/ZmodemFilePicker";
import { useWorkspaceTabs } from "./features/sessions/useWorkspaceTabs";
import { resolveSFTPInitialDirectory } from "./features/sessions/sftpDirectory";
import { useTabActivity } from "./features/sessions/useTabActivity";
import { useAutoReconnect } from "./features/sessions/useAutoReconnect";
import { useSplitWorkspace } from "./features/terminal/useSplitWorkspace";
import { setTerminalSearchState, toggleTerminalSearchOpen } from "./features/terminal/searchState";
import { useTabSplitDrop } from "./features/terminal/useTabSplitDrop";
import { useTransferActivity } from "./features/transfers/useTransferActivity";
import { useNativeZmodemTransfers, zmodemRefKey } from "./features/transfers/useNativeZmodemTransfers";
import QuickCommandBar from "./components/QuickCommandBar";
import QuickCommandManager from "./components/QuickCommandManager";
import { quickCommandTerminalInput } from "./quickCommands";
import { normalizeRemoteDirectory } from "./terminalCwd";
import { DialogProvider, useDialogs } from "./components/DialogProvider";
import ModalSurface from "./components/ModalSurface";
const APP_VERSION = import.meta.env.VITE_APP_VERSION || packageManifest.version;
const initial: AppState = {
  sessions: [],
  groups: [],
  fontSize: "14",
  version: APP_VERSION,
};
type WorkspacePanelKind = "sftp" | "terminalAI";
const WORKSPACE_PANEL_MIN = 300;
const WORKSPACE_PANEL_MAX = 1600;
const WORKSPACE_PANEL_DEFAULT: Record<WorkspacePanelKind, number> = { sftp: 420, terminalAI: 400 };
const workspacePanelPreference = (kind: WorkspacePanelKind) =>
  kind === "sftp" ? "workspaceSFTPWidth" : "workspaceTerminalAIWidth";
const normalizeWorkspacePanelWidth = (value: number | undefined, kind: WorkspacePanelKind) =>
  typeof value === "number" && Number.isFinite(value) && value >= WORKSPACE_PANEL_MIN && value <= WORKSPACE_PANEL_MAX
    ? Math.round(value) : WORKSPACE_PANEL_DEFAULT[kind];
const workspacePanelLimit = (width: number, overlay: boolean) =>
  Math.max(WORKSPACE_PANEL_MIN, Math.min(
    WORKSPACE_PANEL_MAX, Math.floor(width * (overlay ? 0.62 : 0.65)),
    overlay ? WORKSPACE_PANEL_MAX : Math.floor(width - 400),
  ));
const id = () => crypto.randomUUID();
const connectionActionLabel = (status?: Tab["status"]) => {
  switch (status) {
    case "connected": return "common:disconnect";
    case "connecting": return "common:cancelConnecting";
    case "reconnecting": return "common:stopReconnecting";
    case "error": return "common:retryConnection";
    default: return "common:reconnect";
  }
};
export default function App() {
  useTranslation();
  const [data, setData] = useState<AppState | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let current = true;
    setFailed(false);
    (async () => {
      let loaded: AppState;
      try {
        loaded = await api.State();
      } catch {
        if (desktop) {
          if (current) setFailed(true);
          return;
        }
        loaded = initial;
      }
      if (!current) return;
      await initializeI18n(normalizeLanguage(loaded.language));
      if (current) setData(loaded);
    })().catch(() => {
      if (current) setFailed(true);
    });
    return () => {
      current = false;
    };
  }, [attempt]);
  if (!data)
    return (
      <main className="startup-screen" role="status">
        {failed ? (
          <>
            <p>{tr("common:unableToLoadWorkspace")}</p>
            <button onClick={() => setAttempt((n) => n + 1)}>{tr("common:retry")}</button>
          </>
        ) : (
          tr("common:loadingOpenShell")
        )}
      </main>
    );
  return (
    <DialogProvider>
      <Workspace initialState={data} />
    </DialogProvider>
  );
}
function Workspace({ initialState }: { initialState: AppState }) {
  useTranslation();
  const languageLock = useRef(false);
  const [languageSaving, setLanguageSaving] = useState(false);
  const [language, setLanguage] = useState<Language>(
    normalizeLanguage(initialState.language),
  );
  const changeLanguage = async (next: Language) => {
    if (languageLock.current || next === language) return;
    languageLock.current = true;
    setLanguageSaving(true);
    try {
      await api.SavePreference("language", next);
      await i18n.changeLanguage(next);
      setLanguage(next);
      setState((old) => ({ ...old, language: next }));
    } finally {
      languageLock.current = false;
      setLanguageSaving(false);
    }
  };
  const dialogs = useDialogs();
  const { tabs, setTabs, tabsRef, activeID, setActiveID, activeIDRef, update } = useWorkspaceTabs();
  const executedActionMarked = useRef(new Set<string>());
  const markExecutedAction = (ref: Ref) => {
    if (executedActionMarked.current.has(ref.tabId)) return;
    const current = tabsRef.current.find(tab => tab.id === ref.tabId);
    if (!current?.ref || current.ref.generation !== ref.generation ||
      current.ref.sessionId !== ref.sessionId) return;
    executedActionMarked.current.add(ref.tabId);
    update(ref.tabId, tab => tab.ref?.generation === ref.generation &&
      tab.ref.sessionId === ref.sessionId
        ? { ...tab, hasExecutedAction: true } : tab);
  };
  const { hasActiveTransfers } = useTransferActivity();
  const [transferFocusRequest, setTransferFocusRequest] = useState<{ ref: Ref } | null>(null);
  useEffect(() => {
    const offFinished = listen("ssh:transfer-finished", (event: { ref: Ref }) => {
      if (event?.ref) setTransferFocusRequest({ ref: event.ref });
    });
    const offState = listen("ssh:transfer-state", (event: { ref: Ref; active: boolean }) => {
      if (event?.ref && event.active === false) setTransferFocusRequest({ ref: event.ref });
      if (event?.ref && event.active) markExecutedAction(event.ref);
    });
    const offSFTP = listen("sftp:transfer", (event: { ref: Ref; status: string }) => {
      if (event?.ref && ["queued", "running"].includes(event.status)) markExecutedAction(event.ref);
    });
    return () => { offFinished(); offState(); offSFTP(); };
  }, []);
  const [state, setState] = useState(initialState),
    [sidebarMode, setSidebarMode] = useState<"pinned" | "auto-hide">(
      initialState.sessionSidebarMode === "auto-hide" ? "auto-hide" : "pinned",
    ),
    [autoSidebarOpen, setAutoSidebarOpen] = useState(false),
    [detailsExpanded, setDetailsExpanded] = useState(initialState.sessionDetailsExpanded === true),
    [showSessionPicker, setShowSessionPicker] = useState(false),
    [xshellPreview, setXshellPreview] = useState<XshellImportPreview | null>(null),
    [fontSize, setFontSize] = useState(
      Math.max(11, Math.min(24, Number(initialState.fontSize) || 14)),
    ),
    [theme, setTheme] = useState<Theme>(
      initialState.theme === "light" ? "light" : "dark",
    ),
    [terminalTheme, setTerminalTheme] = useState(
      normalizeTerminalTheme(initialState.terminalTheme),
    ),
    [autoCopySelection, setAutoCopySelection] = useState(
      initialState.autoCopySelection === true,
    ),
    [rightClickPaste, setRightClickPaste] = useState(
      initialState.rightClickPaste === true,
    ),
    [confirmMultilinePaste, setConfirmMultilinePaste] = useState(
      initialState.confirmMultilinePaste !== false,
    ),
    [zmodemDownloadMode, setZmodemDownloadMode] = useState<ZmodemDownloadMode>(
      initialState.zmodemDownloadMode === "auto" ? "auto" : "ask",
    ),
    [zmodemConflictPolicy, setZmodemConflictPolicy] = useState<ZmodemConflictPolicy>(
      initialState.zmodemConflictPolicy === "overwrite" || initialState.zmodemConflictPolicy === "skip"
        ? initialState.zmodemConflictPolicy : "rename",
    ),
    [zmodemAutoClose, setZmodemAutoClose] = useState(
      initialState.zmodemAutoClose === true,
    ),
    [terminalDropAction, setTerminalDropAction] = useState<TerminalDropAction>(
      initialState.terminalDropAction === "sftp" ? "sftp" : "zmodem",
    ),
    [showQuickCommandManager, setShowQuickCommandManager] = useState(false),
    [quickCommandFocus, setQuickCommandFocus] = useState(0),
    [terminalSearchOpen, setTerminalSearchOpen] = useState<Record<string, boolean>>({}),
    [logHighlights, setLogHighlights] = useState(initialState.logHighlights === true),
    [dialog, setDialog] = useState<{
      kind: "session" | "settings";
      initialTab?: "ai";
      session?: Session;
      groupID?: string;
    } | null>(null),
    [toast, setToast] = useState<unknown>(""),
    [notice, setNotice] = useState<DisplayText>(""),
    [sessionWidth, setSessionWidth] = useState(
      Math.max(190, Math.min(360, initialState.sessionSidebarWidth ?? 235)),
    ),
    [challenge, setChallenge] = useState<{
      host: HostChallenge;
      tab: Tab;
      secret: string;
      confirmed: boolean;
    } | null>(null),
    [login, setLogin] = useState<{ tab: Tab; secret: string } | null>(null);
  const [fingerprintActionPending, setFingerprintActionPending] = useState(false);
  const [sessionPanels, setSessionPanels] = useState<Record<string, "sftp" | "terminalAI" | null>>({});
  const [terminalAIMounted, setTerminalAIMounted] = useState<Record<string, boolean>>({});
  const [sftpMountedTabs, setSFTPMountedTabs] = useState<Record<string, boolean>>({});
  const [workspaceSFTPWidth, setWorkspaceSFTPWidth] = useState(
    normalizeWorkspacePanelWidth(initialState.workspaceSFTPWidth, "sftp"),
  );
  const [workspaceTerminalAIWidth, setWorkspaceTerminalAIWidth] = useState(
    normalizeWorkspacePanelWidth(initialState.workspaceTerminalAIWidth, "terminalAI"),
  );
  const workareaRef = useRef<HTMLDivElement>(null);
  const terminalHistoryScopes = useRef<Record<string, string>>({});
  const [aiTerminalControls, setAITerminalControls] = useState<Record<string, {taskId: string; generation: number}>>({});
  const [alternateTerminals, setAlternateTerminals] = useState<Record<string, {generation: number; active: boolean}>>({});
  const aiTerminalControlsRef = useRef(aiTerminalControls);
  aiTerminalControlsRef.current = aiTerminalControls;
  const alternateTerminalsRef = useRef(alternateTerminals);
  alternateTerminalsRef.current = alternateTerminals;
  const userInputMarked = useRef(new Set<string>());
  useEffect(() => {
    const off = listen("ai:terminal-control", (event: {
      taskId: string; ref: Ref; active: boolean;
    }) => {
      if (event.active) {
        markExecutedAction(event.ref);
        setAITerminalControls(previous => ({
          ...previous,
          [event.ref.tabId]: { taskId: event.taskId, generation: event.ref.generation },
        }));
      } else {
        setAITerminalControls(previous => {
          const current = previous[event.ref.tabId];
          if (!current || current.taskId !== event.taskId) return previous;
          const next = { ...previous };
          delete next[event.ref.tabId];
          return next;
        });
      }
    });
    return off;
  }, []);
  const [aiSidebarMode, setAISidebarMode] = useState<"pinned" | "auto-hide">(
    initialState.aiSidebarMode === "pinned" ? "pinned" : "auto-hide",
  );
  const [aiSidebarWidth, setAISidebarWidth] = useState(
    Math.max(WORKSPACE_PANEL_MIN, Math.min(WORKSPACE_PANEL_MAX, initialState.aiSidebarWidth ?? 360)),
  );
  const [aiAutoOpen, setAIAutoOpen] = useState(false);
  const [globalAIPendingApproval, setGlobalAIPendingApproval] = useState(false);
  const globalAIPendingApprovalRef = useRef(globalAIPendingApproval);
  globalAIPendingApprovalRef.current = globalAIPendingApproval;
  const [terminalAIPendingApprovals, setTerminalAIPendingApprovals] = useState<Record<string, boolean>>({});
  const aiDockRef = useRef<HTMLDivElement>(null);
  const aiHovered = useRef(false);
  const aiKeyboardFocused = useRef(false);
  const aiPointerFocused = useRef(false);
  const aiHoverTimer = useRef<number | null>(null);
  const aiCloseTimer = useRef<number | null>(null);
  const clearAITimer = (timer: React.MutableRefObject<number | null>) => {
    if (timer.current !== null) window.clearTimeout(timer.current);
    timer.current = null;
  };
  const scheduleAIClose = () => {
    clearAITimer(aiHoverTimer);
    clearAITimer(aiCloseTimer);
    if (aiSidebarMode !== "auto-hide") return;
    aiCloseTimer.current = window.setTimeout(() => {
      aiCloseTimer.current = null;
      if (aiHovered.current) return;
      if (globalAIPendingApprovalRef.current) return;
      if (document.querySelector(".ai-dropdown-popover")) return;
      if (aiKeyboardFocused.current && aiDockRef.current?.contains(document.activeElement)) return;
      const focused = document.activeElement;
      if (focused instanceof HTMLElement && aiDockRef.current?.contains(focused) &&
          !focused.classList.contains("ai-rail")) {
        focused.blur();
      }
      setAIAutoOpen(false);
    }, 300);
  };
  const toggleAIPin = () => {
    const previous = aiSidebarMode;
    const next = previous === "pinned" ? "auto-hide" : "pinned";
    clearAITimer(aiHoverTimer);
    clearAITimer(aiCloseTimer);
    setAIAutoOpen(next === "auto-hide");
    setAISidebarMode(next);
    void api.SavePreference("aiSidebarMode", next).catch(error => {
      setAISidebarMode(current => current === next ? previous : current);
      notify(error);
    });
  };
  useEffect(() => {
    if (aiSidebarMode === "pinned") setAIAutoOpen(false);
  }, [aiSidebarMode]);
  useEffect(() => () => {
    if (aiHoverTimer.current !== null) window.clearTimeout(aiHoverTimer.current);
    if (aiCloseTimer.current !== null) window.clearTimeout(aiCloseTimer.current);
  }, []);
  const maxAISidebarWidth = () => {
    const bodyWidth = aiDockRef.current?.parentElement?.getBoundingClientRect().width || window.innerWidth;
    const sessionDockWidth = sidebarDockRef.current?.getBoundingClientRect().width ||
      (sidebarMode === "pinned" ? sessionWidth : 12);
    // The same cap as terminal AI, measured across the space left after the session dock.
    return workspacePanelLimit(bodyWidth - sessionDockWidth, false);
  };
  const saveAISidebarWidth = (width: number) => {
    const next = Math.max(WORKSPACE_PANEL_MIN, Math.min(maxAISidebarWidth(), Math.round(width)));
    if (next === aiSidebarWidth) return;
    setAISidebarWidth(next);
    void api.SavePreference("aiSidebarWidth", String(next)).catch(notify);
  };
  const startAIResize = (event: React.PointerEvent) => {
    if (aiSidebarMode !== "pinned" || event.button !== 0) return;
    event.preventDefault();
    event.stopPropagation();
    const pointerID = event.pointerId;
    const startX = event.clientX;
    const previous = aiSidebarWidth;
    const startWidth = Math.min(previous, maxAISidebarWidth());
    let next = startWidth;
    try { event.currentTarget.setPointerCapture?.(pointerID); } catch { /* Pointer capture unavailable */ }
    const previousSelection = document.body.style.userSelect;
    const previousCursor = document.body.style.cursor;
    document.body.style.userSelect = "none";
    document.body.style.cursor = "col-resize";
    const move = (e: PointerEvent) => {
      if (e.pointerId !== pointerID) return;
      next = Math.max(WORKSPACE_PANEL_MIN,
        Math.min(maxAISidebarWidth(), Math.round(startWidth + startX - e.clientX)));
      setAISidebarWidth(next);
    };
    const end = (e: PointerEvent) => {
      if (e.pointerId !== pointerID) return;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", end);
      window.removeEventListener("pointercancel", end);
      document.body.style.userSelect = previousSelection;
      document.body.style.cursor = previousCursor;
      if (e.type === "pointercancel") setAISidebarWidth(previous);
      else if (next !== previous)
        void api.SavePreference("aiSidebarWidth", String(next)).catch(notify);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", end);
    window.addEventListener("pointercancel", end);
  };
  const resizeAISidebarByKey = (event: React.KeyboardEvent) => {
    const step = event.shiftKey ? 50 : 10;
    let next: number;
    switch (event.key) {
      case "ArrowLeft": next = aiSidebarWidth + step; break;
      case "ArrowRight": next = aiSidebarWidth - step; break;
      case "Home": next = WORKSPACE_PANEL_MIN; break;
      case "End": next = maxAISidebarWidth(); break;
      default: return;
    }
    event.preventDefault();
    event.stopPropagation();
    saveAISidebarWidth(next);
  };
  const currentPanelWidth = (kind: WorkspacePanelKind) =>
    kind === "sftp" ? workspaceSFTPWidth : workspaceTerminalAIWidth;
  const setPanelWidth = (kind: WorkspacePanelKind, width: number) => {
    if (kind === "sftp") setWorkspaceSFTPWidth(width);
    else setWorkspaceTerminalAIWidth(width);
  };
  const maxPanelWidth = () => {
    const areaWidth = workareaRef.current?.getBoundingClientRect().width || window.innerWidth;
    return workspacePanelLimit(areaWidth, window.innerWidth <= 1280);
  };
  const savePanelWidth = (kind: WorkspacePanelKind, width: number) => {
    const next = Math.max(WORKSPACE_PANEL_MIN, Math.min(WORKSPACE_PANEL_MAX, Math.round(width)));
    if (currentPanelWidth(kind) === next) return;
    setPanelWidth(kind, next);
    void api.SavePreference(workspacePanelPreference(kind), String(next)).catch(notify);
  };
  const startPanelResize = (kind: WorkspacePanelKind, event: React.PointerEvent) => {
    if (event.button !== 0) return;
    event.preventDefault();
    event.stopPropagation();
    const pointerID = event.pointerId;
    const startX = event.clientX;
    const previous = currentPanelWidth(kind);
    const startWidth = Math.min(previous, maxPanelWidth());
    let next = startWidth;
    try { event.currentTarget.setPointerCapture?.(pointerID); } catch { /* Pointer capture unavailable */ }
    const previousSelection = document.body.style.userSelect;
    const previousCursor = document.body.style.cursor;
    document.body.style.userSelect = "none";
    document.body.style.cursor = "col-resize";
    const move = (e: PointerEvent) => {
      if (e.pointerId !== pointerID) return;
      next = Math.max(WORKSPACE_PANEL_MIN, Math.min(maxPanelWidth(), Math.round(startWidth + startX - e.clientX)));
      setPanelWidth(kind, next);
    };
    const end = (e: PointerEvent) => {
      if (e.pointerId !== pointerID) return;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", end);
      window.removeEventListener("pointercancel", end);
      document.body.style.userSelect = previousSelection;
      document.body.style.cursor = previousCursor;
      if (e.type === "pointercancel") setPanelWidth(kind, previous);
      else if (next !== previous)
        void api.SavePreference(workspacePanelPreference(kind), String(next)).catch(notify);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", end);
    window.addEventListener("pointercancel", end);
  };
  const resizePanelByKey = (kind: WorkspacePanelKind, event: React.KeyboardEvent) => {
    const step = event.shiftKey ? 50 : 10;
    let next: number;
    switch (event.key) {
      case "ArrowLeft": next = currentPanelWidth(kind) + step; break;
      case "ArrowRight": next = currentPanelWidth(kind) - step; break;
      case "Home": next = WORKSPACE_PANEL_MIN; break;
      case "End": next = maxPanelWidth(); break;
      default: return;
    }
    event.preventDefault();
    event.stopPropagation();
    savePanelWidth(kind, Math.max(WORKSPACE_PANEL_MIN, Math.min(maxPanelWidth(), next)));
  };
  const sidebarDockRef = useRef<HTMLDivElement>(null);
  const sidebarHovered = useRef(false);
  const sidebarKeyboardFocused = useRef(false);
  const sidebarPointerFocused = useRef(false);
  const sidebarOpenTimer = useRef<number | null>(null);
  const sidebarCloseTimer = useRef<number | null>(null);
  const remoteUploadDirs = useRef<Record<string, string>>({});
  const disconnectInFlight = useRef(new Set<string>());
  const [disconnectingTabs, setDisconnectingTabs] = useState<string[]>([]);
  const autoReconnectRef = useRef(state.autoReconnect !== false);
  autoReconnectRef.current = state.autoReconnect !== false;
  const showDisconnectReasonRef = useRef(state.showDisconnectReason !== false);
  showDisconnectReasonRef.current = state.showDisconnectReason !== false;
  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(""), 5000);
    return () => window.clearTimeout(timer);
  }, [notice]);
  const active = tabs.find((t) => t.id === activeID);
  terminalHistoryScopes.current = assignTerminalHistoryScopes(tabs, terminalHistoryScopes.current);
  const activeTerminalBackground = resolveTerminalTheme(theme, terminalTheme, active?.session.terminalTheme).background;
  const activeSessionPanel = active?.ref && active.status === "connected" ? sessionPanels[activeID] : null;
  const showSFTP = activeSessionPanel === "sftp";
  const showTerminalAI = activeSessionPanel === "terminalAI";
  const showWorkspaceSidePanel = Boolean(activeSessionPanel);
  const aiPinned = aiSidebarMode === "pinned";
  const aiOpen = aiPinned || aiAutoOpen;
  const notify = (error: unknown) => setToast(error);
  const terminalDropActionRef = useRef(terminalDropAction);
  terminalDropActionRef.current = terminalDropAction;
  const {
    batches: nativeBatches,
    dismissedOverlays,
    cancelBatch: cancelNativeBatch,
    dismissOverlay: dismissNativeOverlay,
    openLocalPath,
  } = useNativeZmodemTransfers({
    autoClose: zmodemAutoClose,
    onNotice: notify,
    errorText,
  });
  const startQuickZmodemUpload = (tab: Tab) => {
    if (!tab.ref || tab.status !== "connected") return;
    const ref = tab.ref;
    void (async () => {
      try {
        const paths = await api.NativeZmodemChooseUploadFiles(tab.session.id, tab.session.name);
        if (paths && paths.length > 0) {
          await api.TriggerZmodemUpload(ref, paths);
        }
      } catch (error) {
        notify(error);
      } finally {
        setTransferFocusRequest({ ref });
      }
    })();
  };
  // A stale failure toast from an earlier attempt must not linger over a
  // new login prompt.
  const loginTabID = login?.tab.id;
  useEffect(() => { if (loginTabID) setToast(""); }, [loginTabID]);
  const quitPromptInProgress = useRef(false);
  const onQuitRequested = useRef<() => void>(() => {});
  onQuitRequested.current = () => {
    if (quitPromptInProgress.current) return;
    quitPromptInProgress.current = true;
    void (async () => {
      try {
        const activeTabs = tabsRef.current.filter(isActiveRemoteSession);
        if (activeTabs.length) {
          const busy = activeTabs.some(tab => hasInterruptibleWork(tab, hasActiveTransfers));
          const confirmed = await dialogs.confirm({
            title: message("common:quitActiveSessionsTitle"),
            description: message(busy
              ? "common:quitActiveSessionsBusyDescription"
              : "common:quitActiveSessionsDescription", { count: activeTabs.length }),
            preview: activeTabs.map(sessionLabel).join("\n"),
            tone: "warning",
            confirmLabel: message("common:quitAndDisconnect"),
          });
          if (!confirmed) return;
        }
        await api.QuitConfirmed();
      } catch (error) {
        notify(error);
      } finally {
        quitPromptInProgress.current = false;
      }
    })();
  };
  useEffect(() => {
    if (!desktop) return;
    const off = listen("app:quit-requested", () => onQuitRequested.current());
    void api.SetCloseGuardReady(true).catch(notify);
    return () => {
      off();
      void api.SetCloseGuardReady(false).catch(() => {});
    };
  }, []);

  const {
    layout, splitDirection, splitContainerRef, splitReady,
    visibleTabIDs, paneBoxes, splitHandles,
    applyDrop, undockPane, closeSplit, rotateActiveSplit,
    setSplitRatio, resizeNodeAndSave, startSplitResize,
  } = useSplitWorkspace({
    tabs, activeID, showSFTP: showWorkspaceSidePanel, initialRatio: initialState.splitRatio, onError: notify,
  });
  const { unreadTabIDs, onRemoteOutput } = useTabActivity({ tabs, visibleTabIDs, hasActiveTransfers });
  const { splitDropPreview, onTabPointerMove, onTabPointerDrop, clearDropPreview } = useTabSplitDrop({
    tabs, layout, splitContainerRef, showSFTP: showWorkspaceSidePanel, applyDrop, setActiveID, onError: notify,
  });

  const dropDialogs = useRef(dialogs);
  dropDialogs.current = dialogs;
  useEffect(() => {
    if (!desktop) return;
    return listen("app:files-dropped", ({ x, y, paths }: { x: number; y: number; paths: string[] }) => {
      const target = document.elementFromPoint(x, y);
      if (!target || paths.length === 0) return;
      const pane = target.closest<HTMLElement>(".terminal-pane[data-tab-id]");
      const isRemotePanel = Boolean(target.closest(".workspace-file-panel .sftp-remote"));
      const overTerminal = Boolean(target.closest(".terminal-container"));
      if (!pane && !overTerminal && !isRemotePanel) return;
      const tab = tabsRef.current.find(item =>
        item.id === (pane?.dataset.tabId || activeIDRef.current));
      if (!tab?.ref || tab.status !== "connected") return;
      const ref = tab.ref;
      if (!isRemotePanel && terminalDropActionRef.current === "zmodem") {
        void api.TriggerZmodemUpload(ref, paths).catch(notify);
        return;
      }
      void (async () => {
        const home = await api.SFTPHome(ref);
        const directory = isRemotePanel
          ? (remoteUploadDirs.current[tab.id] || home.remote)
          : (tab.cwdReported && tab.cwd ? tab.cwd : home.remote);
        const approved = await dropDialogs.current.confirm({
          title: tr("sftp:confirmDropTitle"),
          description: tr("sftp:confirmDropDescription", {
            count: paths.length, directory, server: tab.session.name,
          }),
          confirmLabel: tr("sftp:upload"),
        });
        if (!approved) return;
        const existing = new Set((await api.SFTPList(ref, "remote", directory)).map(item => item.name));
        for (const path of paths) {
          const live = tabsRef.current.find(item => item.id === tab.id);
          if (!live?.ref || live.ref.sessionId !== ref.sessionId || live.ref.generation !== ref.generation) return;
          const name = path.split(/[\\/]/).filter(Boolean).at(-1);
          if (!name || name === "." || name === "..") continue;
          let overwrite = false;
          if (existing.has(name)) {
            overwrite = await dropDialogs.current.confirm({
              title: tr("sftp:overwriteTitle"),
              description: tr("sftp:overwriteDescription", { name }),
              tone: "warning",
              confirmLabel: tr("sftp:overwrite"),
            });
            if (!overwrite) continue;
          }
          const destination = directory.replace(/\\/g, "/").replace(/\/$/, "") + "/" + name;
          await api.SFTPTransfer(ref, "upload", path, destination, overwrite, true);
          existing.add(name);
        }
      })().catch(setToast);
    });
  }, []);

  const refresh = async () => {
    try {
      const data = await api.State();
      setState(data);
      setTheme(data.theme === "light" ? "light" : "dark");
      setTerminalTheme(normalizeTerminalTheme(data.terminalTheme));
      setAutoCopySelection(data.autoCopySelection === true);
      setRightClickPaste(data.rightClickPaste === true);
      setConfirmMultilinePaste(data.confirmMultilinePaste !== false);
      setZmodemDownloadMode(data.zmodemDownloadMode === "auto" ? "auto" : "ask");
      setZmodemConflictPolicy(
        data.zmodemConflictPolicy === "overwrite" || data.zmodemConflictPolicy === "skip"
          ? data.zmodemConflictPolicy : "rename",
      );
      setZmodemAutoClose(data.zmodemAutoClose === true);
      setTerminalDropAction(data.terminalDropAction === "sftp" ? "sftp" : "zmodem");
      setLogHighlights(data.logHighlights === true);
      setSplitRatio(Math.min(80, Math.max(20, data.splitRatio ?? 50)));
      if (data.fontSize)
        setFontSize(Math.max(11, Math.min(24, Number(data.fontSize) || 14)));
    } catch (e) {
      if (desktop) notify(e);
    }
  };
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
  }, [theme]);
  useEffect(() => {
    const lost = listen("ssh:connection-lost", (payload: { ref: Ref; reason: string }) => {
      if (!showDisconnectReasonRef.current) return;
      const reasons: Record<string, string> = {
        keepalive_timeout: tr("common:connectionLostReasonKeepaliveTimeout"),
        keepalive_failed: tr("common:connectionLostReasonKeepaliveFailed"),
        network_timeout: tr("common:connectionLostReasonNetworkTimeout"),
        remote_closed: tr("common:connectionLostReasonRemoteClosed"),
        connection_lost: tr("common:connectionLostReasonConnectionLost"),
      };
      update(payload.ref.tabId, t => t.ref?.generation === payload.ref.generation
        ? { ...t, error: reasons[payload.reason] ?? tr("common:connectionLostReasonConnectionLost") } : t);
    });
    const off = listen("ssh:disconnected", (ref: Ref) =>
      update(ref.tabId, t => {
        if (t.ref?.generation !== ref.generation || t.manualDisconnected) return t;
        return {
          ...t, status: autoReconnectRef.current ? "reconnecting" : "disconnected",
          retryCount: 0,
          error: t.error || message("common:connectionInterrupted"),
        };
      }),
    );
    const end = listen("ssh:terminal-ended", (ref: Ref) => {
      const tab = tabsRef.current.find(t => t.id === ref.tabId);
      if (!tab || tab.ref?.generation !== ref.generation || tab.manualDisconnected) return;
      update(ref.tabId, t => t.ref?.generation === ref.generation && !t.manualDisconnected
        ? { ...t, status: "disconnected", manualDisconnected: true,
            localFallbackPending: true,
            error: message("common:terminalProcessEndedReconnectToContinue") }
        : t);
      void api.Disconnect(ref)
        .then(() => update(ref.tabId, t => t.ref?.generation === ref.generation &&
          t.status === "disconnected" && t.manualDisconnected
          ? { ...t, localFallbackPending: false } : t))
        .catch(notify);
    });
    return () => {
      off();
      lost();
      end();
    };
  }, []);
  useEffect(() => {
    if (!toast) return;
    const timer = setTimeout(() => setToast(""), 7000);
    return () => clearTimeout(timer);
  }, [toast]);
  const saveQuickCommands = async (commands: QuickCommand[]) => {
    await api.SavePreference("quickCommands", JSON.stringify(commands));
    setState((current) => ({ ...current, quickCommands: commands }));
  };
  const runQuickCommand = async (command: QuickCommand) => {
    const tab = active;
    if (!tab?.ref || tab.status !== "connected") {
      notify(message("common:connectToAnSshServerFirst"));
      return;
    }
    const risky =
      /(?:^|[;&|\s]+)(?:rm\s+-(?:[a-zA-Z]*r[a-zA-Z]*f|[a-zA-Z]*f[a-zA-Z]*r)|mkfs(?:\.[\w]+)?|dd\s+|shutdown\b|reboot\b|poweroff\b|systemctl\s+(?:stop|restart|disable)\b)/i.test(
        command.command,
      );
    const willRun = /[\r\n]/.test(command.command);
    if (command.confirm || risky) {
      const accepted = await dialogs.confirm({
        title: risky
          ? message("common:confirmDangerousCommand")
          : message("common:confirmQuickCommand"),
        description: message("common:targetTheFollowingCommand", {
          name: tab.session.name,
          action: willRun
            ? tr("common:runAction")
            : tr("common:insertAction"),
        }),
        preview: command.command,
        tone: risky ? "warning" : "default",
        confirmLabel: willRun
          ? message("common:runCommand")
          : message("common:insertCommand"),
      });
      if (!accepted) return;
    }
    const current = tabsRef.current.find((item) => item.id === tab.id);
    if (
      !current ||
      current.status !== "connected" ||
      current.ref?.generation !== tab.ref.generation ||
      current.ref?.sessionId !== tab.ref.sessionId ||
      activeIDRef.current !== tab.id
    ) {
      notify(message("common:sshConnectionChangedOrClosedCommandWasNot"));
      return;
    }
    try {
      const source = quickCommandTerminalInput(command.command);
      const bytes = new TextEncoder().encode(source);
      let binary = "";
      for (const byte of bytes) binary += String.fromCharCode(byte);
      await api.WriteTerminal(tab.ref, btoa(binary));
      markExecutedAction(tab.ref);
      setQuickCommandFocus((n) => n + 1);
    } catch (e) {
      notify(e);
    }
  };
  const runAICommand = async (command: string, targetTab?: Tab) => {
    const tab = targetTab ?? active;
    if (!tab?.ref || tab.status !== "connected") {
      notify(message("common:connectToAnSshServerFirst"));
      return;
    }
    const trimmed = command.replace(/\r\n/g, "\n").trim();
    if (!trimmed) return;
    const risky =
      /(?:^|[;&|\s]+)(?:rm\s+-(?:[a-zA-Z]*r[a-zA-Z]*f|[a-zA-Z]*f[a-zA-Z]*r)|mkfs(?:\.[\w]+)?|dd\s+|shutdown\b|reboot\b|poweroff\b|systemctl\s+(?:stop|restart|disable)\b|chmod\s+-R|chown\s+-R|kill\s+-9|drop\s+(?:table|database)\b)/i.test(
        trimmed,
      );
    const multiline = trimmed.includes("\n");
    if (risky || multiline) {
      const accepted = await dialogs.confirm({
        title: risky
          ? message("common:confirmDangerousCommand")
          : message("common:confirmQuickCommand"),
        description: message("common:targetTheFollowingCommand", {
          name: tab.session.name,
          action: tr("common:runAction"),
        }),
        preview: trimmed,
        tone: risky ? "warning" : "default",
        confirmLabel: message("common:runCommand"),
      });
      if (!accepted) return;
    }
    const current = tabsRef.current.find((item) => item.id === tab.id);
    if (
      !current ||
      current.status !== "connected" ||
      current.ref?.generation !== tab.ref.generation ||
      current.ref?.sessionId !== tab.ref.sessionId ||
      (!targetTab && activeIDRef.current !== tab.id)
    ) {
      notify(message("common:sshConnectionChangedOrClosedCommandWasNot"));
      return;
    }
    try {
      const source = quickCommandTerminalInput(trimmed) + "\r";
      const bytes = new TextEncoder().encode(source);
      let binary = "";
      for (const byte of bytes) binary += String.fromCharCode(byte);
      await api.WriteTerminal(tab.ref, btoa(binary));
      markExecutedAction(tab.ref);
      setQuickCommandFocus((n) => n + 1);
    } catch (e) {
      notify(e);
    }
  };
  const connect = async (tab: Tab, secret = "") => {
    update(tab.id, (t) => ({
      ...t,
      status: "connecting",
      manualDisconnected: false,
      localFallbackPending: false,
      retryCount: 0,
      cloneCwd: t.everConnected ? undefined : t.cloneCwd,
      error: "",
    }));
    try {
      const result = await api.Connect(tab.id, tab.session.id, secret);
      if (!tabsRef.current.some((t) => t.id === tab.id)) {
        await api.CloseTab(tab.id);
        return;
      }
      if (result.challenge) {
        setChallenge({ host: result.challenge, tab, secret, confirmed: false });
        update(tab.id, (t) => ({
          ...t,
          ref: result.ref,
          status: "disconnected",
        }));
        return;
      }
      update(tab.id, (t) => ({
        ...t,
        ref: result.ref,
        status: "connected", everConnected: true,
        home: result.home,
        cwd: result.home,
        cwdReported: false,
        error: "",
      }));
    } catch (e) {
      // A saved password that can no longer be read must be re-entered:
      // open the login prompt instead of only telling the user to do so.
      if (decodeAppError(e)?.code === "couldNotReadLoginCredentialsEnterThemAgain" &&
          tab.session.authType === "password" &&
          !tabsRef.current.find(t => t.id === tab.id)?.manualDisconnected) {
        update(tab.id, (t) => ({ ...t, status: "disconnected", error: "" }));
        setLogin({ tab, secret: "" });
        return;
      }
      update(tab.id, (t) => t.manualDisconnected ? t : ({ ...t, status: "error", error: e }));
      // The terminal pane already shows this error in its panel; a toast
      // with the same text is only useful when the tab is in the background.
      if (!tabsRef.current.find(t => t.id === tab.id)?.manualDisconnected &&
          activeIDRef.current !== tab.id) notify(e);
    }
  };
  const open = (session: Session, afterTabID?: string, cloneCwd?: string) => {
    const tab: Tab = {
      id: id(),
      session,
      ref: null,
      status: "disconnected",
      home: "",
      cwd: "",
      cwdReported: false,
      cloneCwd,
      error: "",
    };
    setTabs((old) => {
      const index = afterTabID
        ? old.findIndex((item) => item.id === afterTabID)
        : -1;
      if (index < 0) return [...old, tab];
      return [...old.slice(0, index + 1), tab, ...old.slice(index + 1)];
    });
    setActiveID(tab.id);
    if (session.authType === "password" && !session.credentialRef)
      setLogin({ tab, secret: "" });
    else setTimeout(() => connect(tab), 0);
  };
  const { stopRetryTimer } = useAutoReconnect({
    tabs,
    tabsRef,
    update,
    enabled: state.autoReconnect !== false,
    maxReconnectAttempts: state.maxReconnectAttempts ?? 10,
    onChallenge: (host, tab) => setChallenge({ host, tab, secret: "", confirmed: false }),
  });
  const autoClosingTabs = useRef(new Set<string>());
  useEffect(() => {
    if ((state.disconnectBehavior ?? "local") !== "close") {
      autoClosingTabs.current.clear();
      return;
    }
    for (const tab of tabs) {
      if (!tab.everConnected || !["disconnected", "error"].includes(tab.status) ||
          autoClosingTabs.current.has(tab.id)) continue;
      autoClosingTabs.current.add(tab.id);
      void close(tab);
    }
  }, [tabs, state.disconnectBehavior]);
  const openFromPicker = (session: Session) => {
    setShowSessionPicker(false);
    open(session);
  };
  const manualConnect = (tab: Tab) => {
    if (disconnectInFlight.current.has(tab.id)) return;
    stopRetryTimer(tab.id);
    if (tab.session.authType === "password" && !tab.session.credentialRef) {
      setLogin({ tab, secret: "" });
    } else {
      void connect(tab);
    }
  };
  const disconnectTab = async (tab: Tab) => {
    if (disconnectInFlight.current.has(tab.id)) return;
    if (!tab.ref && tab.status !== "connecting" && tab.status !== "reconnecting") return;
    const hasTransfers = hasActiveTransfers(tab.ref);
    if (state.confirmActiveDisconnect !== false && hasTransfers) {
      if (!(await dialogs.confirm({
        title: message("common:disconnectRunningTitle"),
        description: message("common:disconnectRunningDescription"),
        tone: "warning",
        confirmLabel: message("common:disconnectAnyway"),
      }))) return;
    }
    disconnectInFlight.current.add(tab.id);
    setDisconnectingTabs([...disconnectInFlight.current]);
    try {
      stopRetryTimer(tab.id);
      update(tab.id, t => ({
        ...t, status: "disconnected", manualDisconnected: true,
        localFallbackPending: true,
        retryCount: 0,
        error: "",
      }));
      try {
        if (tab.status === "reconnecting" || tab.status === "connecting" || !tab.ref) {
          await api.CancelConnecting(tab.id);
        } else {
          await api.Disconnect(tab.ref);
        }
        update(tab.id, t => t.manualDisconnected && t.status === "disconnected" &&
          t.ref?.generation === tab.ref?.generation
          ? { ...t, localFallbackPending: false } : t);
      } catch (error) {
        notify(error);
      }
    } finally {
      disconnectInFlight.current.delete(tab.id);
      setDisconnectingTabs([...disconnectInFlight.current]);
    }
  };
  // Reconnects a live SSH tab on request (for example after a ZMODEM
  // transfer left its terminal unverified). The old connection is closed as
  // a deliberate disconnect, so no auto-retry or local fallback starts in
  // between, and a new one is opened at once.
  const reconnectTab = async (tab: Tab) => {
    if (disconnectInFlight.current.has(tab.id) || !tab.ref) return;
    const ref = tab.ref;
    stopRetryTimer(tab.id);
    update(tab.id, t => t.ref?.generation === ref.generation
      ? { ...t, status: "disconnected", manualDisconnected: true, localFallbackPending: true, retryCount: 0, error: "" }
      : t);
    try {
      await api.Disconnect(ref);
    } catch {
      // The old connection may already be gone; connect anyway.
    }
    const latest = tabsRef.current.find(t => t.id === tab.id);
    if (!latest) return;
    update(tab.id, t => ({ ...t, localFallbackPending: false }));
    manualConnect(latest);
  };
  const closingTabs = useRef(new Set<string>());
  const activeAIFor = (tab: Tab) => Boolean(tab.ref &&
    aiTerminalControlsRef.current[tab.id]?.generation === tab.ref.generation);
  const alternateScreenFor = (tab: Tab) => Boolean(tab.ref &&
    alternateTerminalsRef.current[tab.id]?.generation === tab.ref.generation &&
    alternateTerminalsRef.current[tab.id].active);
  const requiresCloseConfirmation = (tab: Tab) => needsCloseConfirmation(
    tab, hasActiveTransfers, activeAIFor(tab), alternateScreenFor(tab));

  const requestCloseTabs = async (tabIDs: string[]) => {
    const wanted = new Set(tabIDs);
    const initial = tabsRef.current.filter(tab =>
      wanted.has(tab.id) && !closingTabs.current.has(tab.id));
    if (!initial.length) return;
    initial.forEach(tab => closingTabs.current.add(tab.id));
    try {
      const protectedTabs = initial.filter(requiresCloseConfirmation);
      const protectedAtStart = new Set(protectedTabs.map(tab => tab.id));
      if (protectedTabs.length) {
        const multiple = initial.length > 1;
        const active = isActiveRemoteSession(initial[0]);
        const busy = initial.some(tab =>
          hasInterruptibleWork(tab, hasActiveTransfers) || activeAIFor(tab));
        const accepted = await dialogs.confirm(multiple ? {
          title: message("common:closeMultipleSessionsTitle"),
          description: message("common:closeMultipleSessionsDescription", {
            count: initial.length, protectedCount: protectedTabs.length,
          }),
          preview: protectedTabs.map(sessionLabel).join("\n"),
          tone: "warning",
          confirmLabel: message("common:closeSessionAndDisconnect"),
        } : {
          title: message(active ? "common:closeActiveSessionTitle" : "common:closeRunningTask"),
          description: message(active
            ? busy ? "common:closeActiveSessionBusyDescription" : "common:closeActiveSessionDescription"
            : "common:closeActiveSessionDescription", { name: initial[0].session.name }),
          preview: sessionLabel(initial[0]),
          tone: "warning",
          confirmLabel: message(active ? "common:closeSessionAndDisconnect" : "common:closeAnyway"),
        });
        if (!accepted) return;
      }

      const closed = new Set<string>();
      const errors: unknown[] = [];
      for (const snapshot of initial) {
        const current = tabsRef.current.find(tab => tab.id === snapshot.id);
        if (!current) continue;
        // Never close a newer SSH generation based on an older confirmation.
        if (current.ref?.generation !== snapshot.ref?.generation ||
          (!isActiveRemoteSession(snapshot) && isActiveRemoteSession(current))) continue;
        // If an untouched tab became busy while confirming, leave it open.
        if (!protectedAtStart.has(snapshot.id) && requiresCloseConfirmation(current)) continue;
        try {
          stopRetryTimer(snapshot.id);
          await api.CloseTab(snapshot.id);
          closed.add(snapshot.id);
        } catch (error) {
          errors.push(error);
        }
      }
      if (closed.size) {
        const currentTabs = tabsRef.current;
        const currentActiveID = activeIDRef.current;
        if (closed.has(currentActiveID)) {
          const activeIndex = currentTabs.findIndex(tab => tab.id === currentActiveID);
          const remaining = currentTabs.filter(tab => !closed.has(tab.id));
          const neighbor = remaining.filter(tab => currentTabs.indexOf(tab) < activeIndex).at(-1) ??
            remaining.find(tab => currentTabs.indexOf(tab) > activeIndex);
          setActiveID(neighbor?.id ?? "");
        }
        setTabs(old => old.filter(tab => !closed.has(tab.id)));
        setTerminalSearchOpen(old => {
          let next = old;
          for (const tabID of closed) next = setTerminalSearchState(next, tabID, false);
          return next;
        });
        for (const tabID of closed) {
          delete remoteUploadDirs.current[tabID];
          userInputMarked.current.delete(tabID);
          executedActionMarked.current.delete(tabID);
        }
      }
      if (errors.length) notify(errors[0]);
    } finally {
      initial.forEach(tab => closingTabs.current.delete(tab.id));
    }
  };
  const close = (tab: Tab) => requestCloseTabs([tab.id]);
  const removeSession = async (s: Session) => {
    if (tabs.some((t) => t.session.id === s.id)) {
      notify(message("common:closeThisSessionSTerminalTabsFirst"));
      return;
    }
    if (
      !(await dialogs.confirm({
        title: message("common:deleteSshSession"),
        description: message("common:deleteThisCannotBeUndone", {
          name: s.name,
        }),
        tone: "danger",
        confirmLabel: message("common:deleteSession"),
      }))
    )
      return;
    if (tabsRef.current.some((tab) => tab.session.id === s.id)) {
      notify(message("common:closeTheSessionSOpenTerminalTabsFirst"));
      return;
    }
    try {
      await api.DeleteSession(s.id);
      await refresh();
    } catch (e) {
      notify(e);
    }
  };
  const saveSession = async (req: SessionRequest) => {
    const previous = state.sessions.find(
      (session) => session.id === req.session.id,
    );
    try {
      const saved = await api.SaveSession(req);
      setTabs((current) =>
        current.map((tab) =>
          tab.session.id === saved.id ? { ...tab, session: saved } : tab,
        ),
      );
      const connectionChanged =
        previous &&
        (previous.host !== saved.host ||
          previous.port !== saved.port ||
          previous.username !== saved.username ||
          previous.authType !== saved.authType ||
          previous.privateKeyPath !== saved.privateKeyPath ||
          previous.useSSHConfig !== saved.useSSHConfig ||
          (previous.proxyJump ?? "") !== (saved.proxyJump ?? "") ||
          JSON.stringify(previous.localForwards ?? []) !== JSON.stringify(saved.localForwards ?? []) ||
          req.secret !== "" ||
          (previous.credentialRef !== "" && !req.saveSecret));
      const connected = tabsRef.current.some(
        (tab) =>
          tab.session.id === saved.id &&
          (tab.status === "connected" || tab.status === "connecting"),
      );
      setNotice(
        message(
          connected && connectionChanged
            ? "common:sessionConnectionChangesOnNextReconnect"
            : "common:sessionSaved",
        ),
      );
    } finally {
      await refresh();
    }
  };
  const duplicateSession = async (session: Session): Promise<Session | undefined> => {
    try {
      const duplicated = await api.DuplicateSession(session.id);
      await refresh();
      setNotice(message("common:sessionDuplicated"));
      return duplicated;
    } catch (error) {
      notify(error);
      return undefined;
    }
  };
  const openXshellImport = async () => {
    try {
      const preview = await api.PreviewXshellImport();
      if (preview.token) setXshellPreview(preview);
    } catch (error) { notify(error); }
  };
  const previewBackup = async () => {
    try {
      const preview = await api.PreviewSessionBackup();
      if (preview.token) setXshellPreview(preview);
    } catch (error) { notify(error); }
  };
  const exportBackup = async () => {
    try {
      const path = await api.ExportSessionBackup();
      if (path) setNotice(message("sessions:backupSaved"));
    } catch (error) { notify(error); }
  };
  const importXshell = async (ids: string[], conflict: "skip" | "rename") => {
    if (!xshellPreview) return;
    const result = await api.ImportXshell(xshellPreview.token, ids, conflict);
    await refresh();
    setXshellPreview(null);
    setNotice(message("sessions:xshellImportResult", { imported: result.imported, skipped: result.skipped }));
  };
  const group = async (g?: Group, parentID = "") => {
    const name = await dialogs.input({
      icon: g ? "rename" : "create",
      title: g ? message("common:renameFolder") : message("common:newFolder"),
      description: g
        ? message("common:changeThisFolderSName")
        : message("common:createAFolderToOrganizeSshSessions"),
      label: message("common:folderName"),
      defaultValue: g?.name ?? "",
      placeholder: message("common:eGProduction"),
      confirmLabel: g
        ? message("common:saveChanges")
        : message("common:createFolder"),
    });
    if (!name) return;
    try {
      await api.SaveGroup({ id: g?.id ?? "", name: name.trim(), parentId: g?.parentId ?? parentID });
      await refresh();
    } catch (e) {
      notify(e);
    }
  };
  const deleteGroup = async (g: Group) => {
    if (
      !(await dialogs.confirm({
        title: message("common:deleteFolder"),
        description: message("common:deleteItsSshSessionsWillMoveToThe", {
          name: g.name,
        }),
        tone: "danger",
        confirmLabel: message("common:deleteFolder"),
      }))
    )
      return;
    try {
      await api.DeleteGroup(g.id);
      await refresh();
    } catch (e) {
      notify(e);
    }
  };
  const clearSidebarTimer = (timer: React.MutableRefObject<number | null>) => {
    if (timer.current !== null) window.clearTimeout(timer.current);
    timer.current = null;
  };
  const scheduleSidebarClose = () => {
    clearSidebarTimer(sidebarOpenTimer);
    clearSidebarTimer(sidebarCloseTimer);
    if (sidebarMode !== "auto-hide") return;
    sidebarCloseTimer.current = window.setTimeout(() => {
      sidebarCloseTimer.current = null;
      if (sidebarHovered.current) return;
      if (sidebarKeyboardFocused.current &&
          sidebarDockRef.current?.contains(document.activeElement)) return;
      if (document.querySelector(".session-context-menu")) {
        scheduleSidebarClose();
        return;
      }
      const focused = document.activeElement;
      if (focused instanceof HTMLElement && sidebarDockRef.current?.contains(focused) &&
          !focused.classList.contains("session-sidebar-rail")) {
        focused.blur();
      }
      setAutoSidebarOpen(false);
    }, 300);
  };
  const toggleSidebarMode = () => {
    const previous = sidebarMode;
    const next = previous === "pinned" ? "auto-hide" : "pinned";
    clearSidebarTimer(sidebarOpenTimer);
    clearSidebarTimer(sidebarCloseTimer);
    if (next === "auto-hide") setAutoSidebarOpen(true);
    setSidebarMode(next);
    void api.SavePreference("sessionSidebarMode", next).catch(error => {
      setSidebarMode(current => current === next ? previous : current);
      notify(error);
    });
  };
  useEffect(() => {
    if (sidebarMode === "pinned") setAutoSidebarOpen(false);
  }, [sidebarMode]);
  useEffect(() => () => {
    if (sidebarOpenTimer.current !== null) window.clearTimeout(sidebarOpenTimer.current);
    if (sidebarCloseTimer.current !== null) window.clearTimeout(sidebarCloseTimer.current);
  }, []);
  const drag = (event: React.PointerEvent) => {
    if (sidebarMode !== "pinned") return;
    const start = event.clientX;
    const width = sessionWidth;
    let current = width;
    event.currentTarget.setPointerCapture(event.pointerId);
    const move = (e: PointerEvent) => {
      current = Math.max(190, Math.min(360, width + e.clientX - start));
      setSessionWidth(current);
    };
    const end = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", end);
      window.removeEventListener("pointercancel", end);
      if (current !== width) {
        void api.SavePreference("sessionSidebarWidth", String(current)).catch(notify);
      }
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", end);
    window.addEventListener("pointercancel", end);
  };
  return (
    <div
      className="app"
      data-file-drop-target
      style={
        {
          "--session-width": `${sessionWidth}px`,
          "--session-dock-width": `${sidebarMode === "pinned" ? sessionWidth : 12}px`,
          "--ai-width": `${aiSidebarWidth}px`,
        } as React.CSSProperties
      }
    >
      <WindowTitleBar tabs={tabs}
        onSettings={() => setDialog({ kind: "settings" })}
        onNotice={notify}
        nativeBatches={nativeBatches}
        onCancelNative={cancelNativeBatch}
        onOpenLocalPath={openLocalPath} />
      <div className="app-body">
      <div
            ref={sidebarDockRef}
            className={`session-sidebar-dock ${sidebarMode === "auto-hide" ? "session-sidebar-dock--auto" : ""} ${autoSidebarOpen ? "is-open" : ""}`}
            onPointerDownCapture={() => {
              sidebarPointerFocused.current = true;
              sidebarKeyboardFocused.current = false;
            }}
            onMouseEnter={event => {
              if (event.buttons !== 0) return;
              sidebarHovered.current = true;
              clearSidebarTimer(sidebarCloseTimer);
              if (sidebarMode === "auto-hide") {
                clearSidebarTimer(sidebarOpenTimer);
                sidebarOpenTimer.current = window.setTimeout(() => {
                  sidebarOpenTimer.current = null;
                  setAutoSidebarOpen(true);
                }, 150);
              }
            }}
            onMouseLeave={() => {
              sidebarHovered.current = false;
              scheduleSidebarClose();
            }}
            onFocusCapture={event => {
              if (!sidebarPointerFocused.current) sidebarKeyboardFocused.current = true;
              if (sidebarMode === "auto-hide" &&
                  !(event.target as HTMLElement).classList.contains("session-sidebar-rail")) {
                clearSidebarTimer(sidebarOpenTimer);
                clearSidebarTimer(sidebarCloseTimer);
                setAutoSidebarOpen(true);
              }
            }}
            onBlurCapture={event => {
              if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
                sidebarKeyboardFocused.current = false;
                sidebarPointerFocused.current = false;
                scheduleSidebarClose();
              }
            }}
            onKeyDownCapture={event => {
              if (event.key === "Tab" || event.key.startsWith("Arrow")) {
                sidebarPointerFocused.current = false;
                sidebarKeyboardFocused.current = true;
              }
            }}
            onKeyDown={event => {
              if (event.key === "Escape" && sidebarMode === "auto-hide") {
                event.preventDefault();
                event.stopPropagation();
                clearSidebarTimer(sidebarOpenTimer);
                clearSidebarTimer(sidebarCloseTimer);
                sidebarKeyboardFocused.current = false;
                sidebarPointerFocused.current = false;
                setAutoSidebarOpen(false);
                sidebarDockRef.current?.querySelector<HTMLButtonElement>(".session-sidebar-rail")?.focus();
              }
            }}
          >
            {sidebarMode === "auto-hide" && (
              <button
                type="button"
                className="session-sidebar-rail"
                aria-label={tr("sessions:showAutoHiddenSidebar")}
                title={tr("sessions:showAutoHiddenSidebar")}
                aria-controls="session-sidebar-panel"
                aria-expanded={autoSidebarOpen}
                onClick={() => {
                  clearSidebarTimer(sidebarOpenTimer);
                  clearSidebarTimer(sidebarCloseTimer);
                  setAutoSidebarOpen(true);
                }}
              />
            )}
          <SessionTree
            pinned={sidebarMode === "pinned"}
            detailsExpanded={detailsExpanded}
            onToggleDetails={() => {
              const next = !detailsExpanded;
              setDetailsExpanded(next);
              void api.SavePreference("sessionDetailsExpanded", String(next)).catch(error => {
                setDetailsExpanded(current => current === next ? !next : current);
                notify(error);
              });
            }}
            hidden={sidebarMode === "auto-hide" && !autoSidebarOpen}
            onTogglePin={toggleSidebarMode}
            sessions={state.sessions}
            groups={state.groups}
            active={active?.session.id ?? ""}
            onOpen={open}
            onEdit={(session) => setDialog({ kind: "session", session })}
            onDelete={removeSession}
            onDuplicate={duplicateSession}
            onCreateInGroup={(groupID) =>
              setDialog({ kind: "session", groupID })
            }
            onGroup={() => group()}
            onCreateSubgroup={(parent) => group(undefined, parent.id)}
            onImport={openXshellImport}
            onRenameGroup={group}
            onDeleteGroup={deleteGroup}
          />
          </div>
          {sidebarMode === "pinned" && (
            <div className="splitter" onPointerDown={drag} />
          )}
      <main className="workspace" onPointerDownCapture={() => {
        if (sidebarMode === "auto-hide" && autoSidebarOpen) {
          clearSidebarTimer(sidebarCloseTimer);
          setAutoSidebarOpen(false);
        }
        if (aiSidebarMode === "auto-hide" && aiAutoOpen) {
          clearAITimer(aiCloseTimer);
          aiKeyboardFocused.current = false;
          setAIAutoOpen(false);
        }
      }}>
        <WorkspaceTabStrip tabs={tabs} activeID={activeID} unreadTabIDs={unreadTabIDs}
          disconnectBehavior={state.disconnectBehavior ?? "local"}
          onActivate={setActiveID}
          onDuplicate={tab => open(tab.session, tab.id,
            tab.status === "connected" && tab.cwdReported
              ? normalizeRemoteDirectory(tab.cwd) ?? undefined : undefined)}
          onClose={tab => { void close(tab); }}
          onCloseTabs={targetTabs => { void requestCloseTabs(targetTabs.map(tab => tab.id)); }}
          onReconnect={manualConnect}
          onDisconnect={tab => { void disconnectTab(tab); }}
          onNewTab={() => setShowSessionPicker(true)}
          onTabPointerMove={onTabPointerMove}
          onTabPointerDrop={onTabPointerDrop}
          onTabDragEnd={clearDropPreview}
          onDropOnStrip={undockPane}
          onReorder={(sourceID, targetID, placement) =>
            setTabs(current => reorderTabs(current, sourceID, targetID, placement))} />
        {!tabs.length ? (
          <div className="workspace-empty">
            <div className="terminal-emblem">
              <Terminal size={41} strokeWidth={1.3} />
              <span />
            </div>
            <span className="eyebrow">{tr("common:lighterConnection")}</span>
            <h1>{tr("common:connectYourServerGetToWork")}</h1>
            <p>
              {tr("common:doubleClickASessionOnTheLeftTo")}
            </p>
            <button
              className="primary"
              onClick={() => setDialog({ kind: "session" })}
            >
              <Plus size={16} />
              {tr("common:newSshSession")}
              <ArrowRight size={15} />
            </button>
            <div className="welcome-features">
              <span>
                <Server size={15} />
                {tr("common:sessions")}
              </span>
              <span>
                <Terminal size={15} />
                {tr("common:sshTerminal")}
              </span>
              <span>
                <FolderOpen size={15} />
                {tr("sftp:fileManager")}
              </span>
            </div>
            <div className="empty-shortcut">
              {tr("common:doubleClickASessionOnTheLeftTo")}
            </div>
            {!desktop && (
              <div className="preview-notice">
                {tr("common:interfacePreviewUseTheWindowsAppForSsh")}
              </div>
            )}
          </div>
        ) : (
          <>
            <div className="terminal-toolbar">
              <span>
                <Server size={13} />
                {active?.session.username}@{active?.session.host}:
                {active?.session.port}
              </span>
              <div>
                {splitReady && (
                  <>
                    <button title={tr("terminal:rotateSplit")} aria-label={tr("terminal:rotateSplit")}
                      onClick={rotateActiveSplit}>
                      {splitDirection === "columns" ? <Rows2 size={14} /> : <Columns2 size={14} />}
                    </button>
                    <button title={tr("terminal:closeSplit")} aria-label={tr("terminal:closeSplit")}
                      onClick={closeSplit}><X size={14} /></button>
                  </>
                )}
                <button
                  className="workspace-panel-toggle"
                  title={tr("terminal:findInTerminal")}
                  aria-label={tr("terminal:findInTerminal")}
                  aria-pressed={Boolean(active && terminalSearchOpen[active.id])}
                  disabled={active?.status !== "connected"}
                  onClick={() => {
                    if (!active) return;
                    setTerminalSearchOpen(current => toggleTerminalSearchOpen(current, active.id));
                  }}
                >
                  <Search size={14} />
                </button>
                <button
                  className={`workspace-panel-toggle ${active && terminalAIPendingApprovals[active.id] ? "has-attention" : ""}`}
                  title={tr("ai:terminalAIButton")}
                  aria-label={tr("ai:terminalAIButton")}
                  aria-pressed={showTerminalAI}
                  disabled={active?.status !== "connected" && !showTerminalAI}
                  onClick={() => {
                    if (!active) return;
                    setSessionPanels(old => ({
                      ...old,
                      [active.id]: old[active.id] === "terminalAI" ? null : "terminalAI",
                    }));
                    setTerminalAIMounted(old => ({ ...old, [active.id]: true }));
                  }}
                >
                  <Sparkles size={14} />
                </button>
                <button
                  title={tr("terminal:sendFilesViaZmodem")}
                  aria-label={tr("terminal:sendFilesViaZmodem")}
                  disabled={active?.status !== "connected"}
                  onClick={() => {
                    if (active) startQuickZmodemUpload(active);
                  }}
                >
                  <Upload size={14} />
                </button>
                <button
                  className="workspace-panel-toggle"
                  title={tr(showSFTP ? "sftp:closeFilePanel" : "sftp:openFileManager")}
                  aria-label={tr("sftp:fileManager")}
                  aria-pressed={showSFTP}
                  disabled={active?.status !== "connected"}
                  onClick={() => {
                    if (!active) return;
                    setSFTPMountedTabs(old => old[active.id] ? old : { ...old, [active.id]: true });
                    setSessionPanels(old => ({
                      ...old,
                      [active.id]: old[active.id] === "sftp" ? null : "sftp",
                    }));
                  }}
                >
                  <FolderOpen size={14} />
                </button>
                <button
                  title={tr(connectionActionLabel(active?.status))}
                  aria-label={tr(connectionActionLabel(active?.status))}
                  disabled={!active || disconnectingTabs.includes(active.id)}
                  onClick={() => {
                    if (!active) return;
                    if (["connected", "connecting", "reconnecting"].includes(active.status)) {
                      void disconnectTab(active);
                    } else {
                      manualConnect(active);
                    }
                  }}
                >
                  {active?.status === "connected" ? <Unplug size={14} /> :
                    active?.status === "connecting" || active?.status === "reconnecting"
                      ? <X size={14} /> : <RefreshCw size={14} />}
                </button>
              </div>
            </div>
            <div ref={workareaRef} className={`workspace-workarea ${showWorkspaceSidePanel ? "with-sftp" : ""}`}>
            <div ref={splitContainerRef}
              className={`terminal-container ${splitReady ? `terminal-split terminal-split-${splitDirection}` : ""}`}
              style={{ "--terminal-background": activeTerminalBackground } as CSSProperties}>
              {tabs.map((tab) => (
                <TerminalPane
                  key={tab.id}
                  tab={tab}
                  disconnectBehavior={state.disconnectBehavior ?? "local"}
                  localShell={state.localShell ?? "powershell"}
                  preserveHistory={state.preserveTerminalHistory !== false}
                  showDisconnectReason={state.showDisconnectReason !== false}
                  active={tab.id === activeID}
                  visible={visibleTabIDs.includes(tab.id)}
                  paneBounds={splitReady ? paneBoxes[tab.id] : undefined}
                  onUndock={splitReady ? () => {
                    undockPane(tab.id);
                    if (activeID === tab.id) {
                      setActiveID(visibleTabIDs.find(id => id !== tab.id) ?? activeID);
                    }
                  } : undefined}
                  onActivate={() => setActiveID(tab.id)}
                  aiControlled={Boolean(tab.ref && aiTerminalControls[tab.id]?.generation === tab.ref.generation)}
                  onTakeControl={() => {
                    const task = aiTerminalControls[tab.id];
                    if (task) void api.AIStop(task.taskId).catch(notify);
                  }}
                  onAlternateScreenChange={(ref, alternate) => {
                    const current = tabsRef.current.find(item => item.id === ref.tabId);
                    if (!current?.ref || current.ref.generation !== ref.generation) return;
                    setAlternateTerminals(previous => {
                      const existing = previous[ref.tabId];
                      if (existing?.generation === ref.generation && existing.active === alternate) return previous;
                      return { ...previous, [ref.tabId]: { generation: ref.generation, active: alternate } };
                    });
                  }}
                  onRemoteOutput={onRemoteOutput}
                  onUserInput={ref => {
                    if (userInputMarked.current.has(ref.tabId)) return;
                    const current = tabsRef.current.find(tab => tab.id === ref.tabId);
                    if (!current?.ref || current.ref.generation !== ref.generation ||
                      current.ref.sessionId !== ref.sessionId) return;
                    userInputMarked.current.add(ref.tabId);
                    update(ref.tabId, tab => tab.ref?.generation === ref.generation &&
                      tab.ref.sessionId === ref.sessionId
                        ? { ...tab, hasUserInput: true } : tab);
                  }}
                  onDirectoryChange={(ref, directory) => {
                    update(ref.tabId, current =>
                      current.ref?.sessionId === ref.sessionId &&
                      current.ref?.generation === ref.generation &&
                      (current.cwd !== directory || !current.cwdReported)
                        ? { ...current, cwd: directory, cwdReported: true } : current,
                    );
                  }}
                  fontSize={fontSize}
                  theme={theme}
                  terminalTheme={terminalTheme}
                  autoCopySelection={autoCopySelection}
                  rightClickPaste={rightClickPaste}
                  logHighlights={logHighlights}
                  confirmMultilinePaste={confirmMultilinePaste}
                  onNotice={notify}
                  commandFocusVersion={quickCommandFocus}
                  searchOpen={Boolean(terminalSearchOpen[tab.id])}
                  onSearchOpenChange={open =>
                    setTerminalSearchOpen(current => setTerminalSearchState(current, tab.id, open))
                  }
                  transferFocusRequest={transferFocusRequest ?? undefined}
                  zmodemBatch={tab.ref ? nativeBatches[zmodemRefKey(tab.ref)] : undefined}
                  zmodemOverlayDismissed={tab.ref ? Boolean(dismissedOverlays[zmodemRefKey(tab.ref)]) : false}
                  zmodemAutoClose={zmodemAutoClose}
                  onZmodemAutoCloseChange={enabled => {
                    setZmodemAutoClose(enabled);
                    void api.SavePreference("zmodemAutoClose", String(enabled)).catch(notify);
                  }}
                  onZmodemCancel={() => {
                    if (!tab.ref) return;
                    const k = zmodemRefKey(tab.ref);
                    const b = nativeBatches[k];
                    if (b) cancelNativeBatch(k, b);
                    else void api.CancelNativeZmodemInteractiveTransfer(tab.ref).catch(notify);
                  }}
                  onZmodemDismissOverlay={() => {
                    if (tab.ref) dismissNativeOverlay(zmodemRefKey(tab.ref));
                  }}
                  onZmodemOpenLocalPath={openLocalPath}
                  onZmodemSendFiles={() => startQuickZmodemUpload(tab)}
                  onRetry={() => {
                    const current = tabsRef.current.find(item => item.id === tab.id);
                    if (current) manualConnect(current);
                  }}
                  onEditSession={() => {
                    const session = state.sessions.find(item => item.id === tab.session.id) ?? tab.session;
                    setDialog({ kind: "session", session });
                  }}
                  onReconnect={() => {
                    const current = tabsRef.current.find(item => item.id === tab.id);
                    if (current) void reconnectTab(current);
                  }}
                  onError={(text) => {
                    update(tab.id, (t) => ({
                      ...t,
                      status: "error",
                      error: text,
                    }));
                    if (tab.ref) api.Disconnect(tab.ref).catch(() => {});
                    if (activeIDRef.current !== tab.id) notify(text);
                  }}
                />
              ))}
              {splitDropPreview && (
                <div className={`terminal-split-drop-preview terminal-split-drop-${splitDropPreview.intent.zone} ${splitDropPreview.intent.mode === "smart" ? "is-smart" : ""} ${splitDropPreview.invalid ? "is-invalid" : ""}`}
                  style={{
                    left: splitDropPreview.left, top: splitDropPreview.top,
                    width: splitDropPreview.width, height: splitDropPreview.height,
                  }} aria-hidden="true">
                  <span>{splitDropPreview.invalid
                    ? tr("terminal:splitPaneLimit")
                    : splitDropPreview.intent.mode === "smart"
                    ? tr("terminal:dropSplitSmart")
                    : tr(({
                      left: "terminal:dropSplitLeft", right: "terminal:dropSplitRight",
                      top: "terminal:dropSplitTop", bottom: "terminal:dropSplitBottom",
                    } as const)[splitDropPreview.intent.zone])}</span>
                </div>
              )}
              {splitReady && splitHandles.map(handle => (
                <div key={handle.id} className="terminal-split-handle"
                  style={{ left: handle.left, top: handle.top, width: handle.width, height: handle.height }}
                  role="separator" tabIndex={0}
                  aria-label={tr("terminal:resizeSplit")}
                  aria-orientation={handle.direction === "columns" ? "vertical" : "horizontal"}
                  aria-valuemin={20} aria-valuemax={80} aria-valuenow={handle.ratio}
                  title={tr("terminal:resetSplitRatio")}
                  onPointerDown={event => startSplitResize(event, handle)}
                  onDoubleClick={() => resizeNodeAndSave(handle.id, 50)}
                  onKeyDown={event => {
                    const increment = event.shiftKey ? 10 : 5;
                    if (event.key === "Home" || event.key === "End") {
                      event.preventDefault();
                      resizeNodeAndSave(handle.id, event.key === "Home" ? 20 : 80);
                    } else if (
                      (handle.direction === "columns" && ["ArrowLeft", "ArrowRight"].includes(event.key)) ||
                      (handle.direction === "rows" && ["ArrowUp", "ArrowDown"].includes(event.key))
                    ) {
                      event.preventDefault();
                      resizeNodeAndSave(handle.id,
                        handle.ratio + (["ArrowRight", "ArrowDown"].includes(event.key) ? increment : -increment));
                    }
                  }}
                />
              ))}
              {(active?.status === "connecting" || active?.status === "reconnecting") && (
                <div className="terminal-overlay">
                  <LoaderCircle size={23} className="spin" />
                  <p>
                    {active?.status === "reconnecting" ? tr("common:reconnecting") : tr("common:connecting")}
                    {active.session.host}…
                  </p>
                </div>
              )}
            </div>
            {tabs.filter(tab => tab.ref && tab.status === "connected").map(tab => {
              const visible = showSFTP && tab.id === activeID;
              return (
                <aside key={tab.id} className="workspace-file-panel"
                  aria-label={tr("sftp:fileManager")} aria-hidden={!visible}
                  style={visible ? { "--workspace-panel-width": `${workspaceSFTPWidth}px` } as CSSProperties : { display: "none" }}>
                  {sftpMountedTabs[tab.id] && (
                    <>
                    <div className="workspace-panel-resize-handle" role="separator" tabIndex={0}
                      aria-label={tr("sftp:resizePanelWidth")} aria-orientation="vertical"
                      aria-valuemin={WORKSPACE_PANEL_MIN} aria-valuemax={WORKSPACE_PANEL_MAX}
                      aria-valuenow={workspaceSFTPWidth} title={tr("sftp:resetPanelWidth")}
                      onPointerDown={event => startPanelResize("sftp", event)}
                      onDoubleClick={() => savePanelWidth("sftp", WORKSPACE_PANEL_DEFAULT.sftp)}
                      onKeyDown={event => resizePanelByKey("sftp", event)} />
                    <SFTPView refID={tab.ref!} onNotice={notify}
                      initialRemoteDirectory={resolveSFTPInitialDirectory(remoteUploadDirs.current[tab.id], tab)}
                      cwdReported={tab.cwdReported === true}
                      terminalDirectory={tab.cwdReported ? tab.cwd : undefined}
                      onRemoteDirectoryChange={directory => {
                        remoteUploadDirs.current[tab.id] = directory;
                      }} workspaceVisible={visible} hideTaskQueue />
                    </>
                  )}

                </aside>
              );
            })}
            {tabs.filter(tab => terminalAIMounted[tab.id]).map(tab => {
              const visible = showTerminalAI && tab.id === activeID;
              return (
                <div key={tab.id} className="workspace-file-panel workspace-terminal-ai-panel"
                  aria-hidden={!visible}
                  style={visible ? { "--workspace-panel-width": `${workspaceTerminalAIWidth}px` } as CSSProperties : { display: "none" }}>
                  {visible && <div className="workspace-panel-resize-handle" role="separator" tabIndex={0}
                    aria-label={tr("ai:resizeTerminalAiPanel")} aria-orientation="vertical"
                    aria-valuemin={WORKSPACE_PANEL_MIN} aria-valuemax={WORKSPACE_PANEL_MAX}
                    aria-valuenow={workspaceTerminalAIWidth} title={tr("ai:resetTerminalAiPanelWidth")}
                    onPointerDown={event => startPanelResize("terminalAI", event)}
                    onDoubleClick={() => savePanelWidth("terminalAI", WORKSPACE_PANEL_DEFAULT.terminalAI)}
                    onKeyDown={event => resizePanelByKey("terminalAI", event)} />}
                  <AISidebar tabs={[tab]} active={tab} pinned isOpen={visible}
                    terminalScopeId={terminalHistoryScopes.current[tab.id]}
                    terminalAlternate={Boolean(tab.ref && alternateTerminals[tab.id]?.generation === tab.ref.generation && alternateTerminals[tab.id]?.active)}
                    onTogglePin={() => {}}
                    onOpenAISettings={() => setDialog({ kind: "settings", initialTab: "ai" })}
                    onRunCommand={tab.status === "connected" && tab.ref ? (cmd => void runAICommand(cmd, tab)) : undefined}
                    onPendingApprovalChange={pending => {
                      setTerminalAIPendingApprovals(old => {
                        if (Boolean(old[tab.id]) === pending) return old;
                        const next = { ...old };
                        if (pending) next[tab.id] = true;
                        else delete next[tab.id];
                        return next;
                      });
                      if (pending && !visible) {
                        notify(tr("ai:approvalPendingNotice"));
                      }
                    }} />
                </div>
              );
            })}
            </div>
            {(
              <QuickCommandBar
                tab={active}
                commands={state.quickCommands ?? []}
                onManage={() => setShowQuickCommandManager(true)}
                onRun={runQuickCommand}
              />
            )}
          </>
        )}
      </main>
      <div ref={aiDockRef}
        className={`ai-dock ${!aiPinned ? "ai-dock--auto" : ""} ${aiOpen ? "is-open" : ""}`}
        onPointerDownCapture={() => {
          aiPointerFocused.current = true;
          aiKeyboardFocused.current = false;
        }}
        onMouseEnter={event => {
          if (event.buttons !== 0) return;
          aiHovered.current = true;
          clearAITimer(aiCloseTimer);
          if (aiSidebarMode === "auto-hide") {
            clearAITimer(aiHoverTimer);
            aiHoverTimer.current = window.setTimeout(() => {
              aiHoverTimer.current = null;
              setAIAutoOpen(true);
            }, 150);
          }
        }}
        onMouseLeave={() => {
          aiHovered.current = false;
          scheduleAIClose();
        }}
        onFocusCapture={event => {
          if (!aiPointerFocused.current) aiKeyboardFocused.current = true;
          if (aiSidebarMode === "auto-hide" &&
              !(event.target as HTMLElement).classList.contains("ai-rail")) {
            clearAITimer(aiHoverTimer);
            clearAITimer(aiCloseTimer);
            setAIAutoOpen(true);
          }
        }}
        onBlurCapture={event => {
          const related = event.relatedTarget as Node | null;
          if (!event.currentTarget.contains(related) && !(related instanceof Element && related.closest(".ai-dropdown-popover"))) {
            aiKeyboardFocused.current = false;
            aiPointerFocused.current = false;
            scheduleAIClose();
          }
        }}
        onKeyDownCapture={event => {
          if (event.key === "Tab" || event.key.startsWith("Arrow")) {
            aiPointerFocused.current = false;
            aiKeyboardFocused.current = true;
          }
        }}
        onKeyDown={event => {
          if (event.key === "Escape" && aiSidebarMode === "auto-hide") {
            event.preventDefault();
            event.stopPropagation();
            clearAITimer(aiHoverTimer);
            clearAITimer(aiCloseTimer);
            aiKeyboardFocused.current = false;
            aiPointerFocused.current = false;
            setAIAutoOpen(false);
            aiDockRef.current?.querySelector<HTMLButtonElement>(".ai-rail")?.focus();
          }
        }}
      >
        {!aiPinned && (
          <button type="button" className={`ai-rail ${globalAIPendingApproval ? "ai-rail--attention" : ""}`}
            title={tr("ai:expandAiAssistant")} aria-label={tr("ai:expandAiAssistant")}
            aria-controls="global-ai-panel"
            aria-expanded={aiOpen}
            onClick={() => {
              clearAITimer(aiHoverTimer);
              clearAITimer(aiCloseTimer);
              setAIAutoOpen(true);
            }} />
        )}
        {aiPinned && (
          <div className="ai-dock-splitter" onPointerDown={startAIResize}
            onDoubleClick={() => saveAISidebarWidth(360)}
            onKeyDown={resizeAISidebarByKey}
            role="separator" tabIndex={0} aria-orientation="vertical"
            aria-valuemin={WORKSPACE_PANEL_MIN} aria-valuemax={WORKSPACE_PANEL_MAX}
            aria-valuenow={aiSidebarWidth} aria-label={tr("ai:resizeAiSidebar")} />
        )}
        <AISidebar tabs={tabs} active={active} pinned={aiPinned} isOpen={aiOpen}
          onTogglePin={toggleAIPin}
          onOpenAISettings={() => setDialog({ kind: "settings", initialTab: "ai" })}
          onRunCommand={active?.status === "connected" && active.ref ? (cmd => void runAICommand(cmd)) : undefined}
          onPendingApprovalChange={pending => {
            setGlobalAIPendingApproval(pending);
            if (pending && !aiPinned) {
              clearAITimer(aiCloseTimer);
              setAIAutoOpen(true);
            }
          }} />
      </div>
      </div>
      {showSessionPicker && (
        <SessionPicker
          sessions={state.sessions}
          groups={state.groups}
          openedSessionIds={tabs.map((tab) => tab.session.id)}
          onConnect={openFromPicker}
          onOpenNewTab={(session) => {
            setShowSessionPicker(false);
            open(session);
          }}
          onEdit={(session) => {
            setShowSessionPicker(false);
            setDialog({ kind: "session", session });
          }}
          onDelete={(session) => void removeSession(session)}
          onNew={() => {
            setShowSessionPicker(false);
            setDialog({ kind: "session" });
          }}
          onNewGroup={() => void group()}
          onClose={() => setShowSessionPicker(false)}
        />
      )}
      {xshellPreview && (
        <XshellImportDialog
          preview={xshellPreview}
          onClose={() => setXshellPreview(null)}
          onImport={importXshell}
        />
      )}
      {dialog && (
        <SettingsDialog
          key={`${dialog.kind}-${dialog.session?.id ?? dialog.groupID ?? ""}`}
          {...dialog}
          sessionConnected={
            !!dialog.session &&
            tabs.some(
              (tab) =>
                tab.session.id === dialog.session?.id &&
                (tab.status === "connected" || tab.status === "connecting"),
            )
          }
          groups={state.groups}
          language={language}
          languageSaving={languageSaving}
          onLanguage={changeLanguage}
          fontSize={fontSize}
          theme={theme}
          onTheme={setTheme}
          terminalTheme={terminalTheme}
          onTerminalTheme={setTerminalTheme}
          autoCopySelection={autoCopySelection}
          onAutoCopySelection={setAutoCopySelection}
          rightClickPaste={rightClickPaste}
          onRightClickPaste={setRightClickPaste}
          logHighlights={logHighlights}
          onLogHighlights={setLogHighlights}
          confirmMultilinePaste={confirmMultilinePaste}
          onConfirmMultilinePaste={setConfirmMultilinePaste}
          onClose={() => setDialog(null)}
          onSession={saveSession}
          onExportSessionBackup={exportBackup}
          onImportSessionBackup={previewBackup}
          onRefresh={refresh}
          onFont={setFontSize}
          onPreferenceError={notify}
          keepAliveSeconds={state.keepAliveSeconds}
          autoReconnect={state.autoReconnect}
          maxReconnectAttempts={state.maxReconnectAttempts}
          showDisconnectReason={state.showDisconnectReason}
          confirmActiveDisconnect={state.confirmActiveDisconnect}
          disconnectBehavior={state.disconnectBehavior}
          localShell={state.localShell}
          preserveTerminalHistory={state.preserveTerminalHistory}
          zmodemDownloadMode={zmodemDownloadMode}
          onZmodemDownloadMode={setZmodemDownloadMode}
          zmodemConflictPolicy={zmodemConflictPolicy}
          onZmodemConflictPolicy={setZmodemConflictPolicy}
          zmodemAutoClose={zmodemAutoClose}
          onZmodemAutoClose={setZmodemAutoClose}
          terminalDropAction={terminalDropAction}
          onTerminalDropAction={setTerminalDropAction}
        />
      )}
      {showQuickCommandManager && (
        <QuickCommandManager
          commands={state.quickCommands ?? []}
          groups={state.groups}
          sessions={state.sessions}
          onSave={saveQuickCommands}
          onClose={() => setShowQuickCommandManager(false)}
        />
      )}
      {login && (
        <ModalSurface
          className="compact-dialog"
          aria-label={tr("common:connect")}
          onDismiss={() => setLogin(null)}
        >
            <ShieldCheck className="dialog-icon" size={24} />
            <h2>
              {tr("common:connect")}
              {login.tab.session.name}
            </h2>
            <p className="muted">
              {login.tab.session.username}@{login.tab.session.host}:
              {login.tab.session.port}
            </p>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const value = login;
                setLogin(null);
                connect(value.tab, value.secret);
              }}
            >
              <label>
                {login.tab.session.authType === "key"
                  ? tr("common:keyPassphraseLeaveEmptyForUnencryptedKeys")
                  : tr("common:password")}
                <input
                  autoFocus
                  type="password"
                  value={login.secret}
                  onChange={(e) =>
                    setLogin({ ...login, secret: e.target.value })
                  }
                />
              </label>
              <p className="small muted">
                {tr("common:usedForThisConnectionOnlyNotSavedTo")}
              </p>
              <footer>
                <button
                  type="button"
                  className="secondary"
                  onClick={() => setLogin(null)}
                >
                  {tr("common:cancel")}
                </button>
                <button className="primary" type="submit">
                  {tr("common:connect")}
                </button>
              </footer>
            </form>
        </ModalSurface>
      )}
      {challenge && (
        <ModalSurface
          className="compact-dialog host-fingerprint-dialog"
          aria-label={challenge.host.changed ? tr("common:serverFingerprintChanged") : tr("common:verifyServerFingerprint")}
          onDismiss={() => {
            if (!fingerprintActionPending) setChallenge(null);
          }}
          closeOnBackdrop={false}
          locked={fingerprintActionPending}
        >
          <ShieldCheck className="dialog-icon" size={25} />
          <h2>
            {challenge.host.changed
              ? tr("common:serverFingerprintChanged")
              : tr("common:verifyServerFingerprint")}
          </h2>
          <p className="muted">{challenge.host.address}</p>
          {challenge.host.changed && challenge.host.previousFingerprint && (
            <div className="fingerprint-section">
              <span className="fingerprint-label">{tr("common:previousTrustedFingerprint")}</span>
              <div className="fingerprint-previous">
                <code>{challenge.host.previousFingerprint}</code>
              </div>
            </div>
          )}
          <div className="fingerprint-section">
            <span className="fingerprint-label">{tr("common:presentedFingerprint")}</span>
            <div className="fingerprint-field">
              <code className="fingerprint">{challenge.host.fingerprint}</code>
              <button
                type="button"
                className="fingerprint-copy"
                title={tr("common:copyFingerprint")}
                aria-label={tr("common:copyFingerprint")}
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(challenge.host.fingerprint);
                    setNotice(message("common:fingerprintCopied"));
                  } catch (error) {
                    notify(error);
                  }
                }}
              >
                <Copy size={15} />
              </button>
            </div>
          </div>
          <p>
            {challenge.host.changed
              ? tr("common:connectionBlockedVerifyWhyTheServerKeyChanged")
              : tr("common:verifyTheFingerprintWithYourServerAdministratorOr")}
          </p>
          {challenge.host.changed && (
            <label className="fingerprint-confirmation">
              <input
                type="checkbox"
                checked={challenge.confirmed}
                disabled={fingerprintActionPending}
                onChange={event => {
                  const confirmed = event.target.checked;
                  setChallenge(current => current ? { ...current, confirmed } : current);
                }}
              />
              <span>{tr("common:confirmFingerprintReplacement")}</span>
            </label>
          )}
          <footer>
            <button
              className="secondary"
              disabled={fingerprintActionPending}
              onClick={() => setChallenge(null)}
            >
              {tr("common:cancel")}
            </button>
            <button
              className="primary"
              disabled={fingerprintActionPending || (challenge.host.changed && !challenge.confirmed)}
              onClick={async () => {
                const value = challenge;
                setFingerprintActionPending(true);
                try {
                  if (value.host.changed) {
                    await api.UpdateHostFingerprint(value.host.id, true);
                  } else {
                    await api.TrustHost(value.host.id);
                  }
                  setChallenge(null);
                  await connect(value.tab, value.secret);
                } catch (error) {
                  notify(error);
                } finally {
                  setFingerprintActionPending(false);
                }
              }}
            >
              {fingerprintActionPending
                ? tr("common:updatingFingerprint")
                : challenge.host.changed
                  ? tr("common:updateFingerprintAndConnect")
                  : tr("common:trustAndConnect")}
            </button>
          </footer>
        </ModalSurface>
      )}
      <ZmodemFilePicker activeRef={active?.ref ?? undefined} downloadMode={zmodemDownloadMode} onNotice={notify}
        onClosed={ref => setTransferFocusRequest({ ref })} />
       
      {!!notice && !toast && (
        <div className="toast toast--success" role="status">
          <Check size={16} />
          <span>{renderMessage(notice)}</span>
          <button
            title={tr("common:dismissNotification")}
            onClick={() => setNotice("")}
          >
            <X size={14} />
          </button>
        </div>
      )}
      {!!toast && (
        <div className="toast" role="alert">
          <AlertCircle size={16} />
          <span>{errorText(toast)}</span>
          <button
            title={tr("common:dismissNotification")}
            onClick={() => setToast("")}
          >
            <X size={14} />
          </button>
        </div>
      )}
    </div>
  );
}
