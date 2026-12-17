export interface Session {
  id: string;
  groupId: string;
  name: string;
  host: string;
  port: number;
  username: string;
  authType: string;
  privateKeyPath: string;
  useSSHConfig?: boolean;
  proxyJump?: string;
  jumpReusePassword?: boolean;
  localForwards?: LocalForward[];
  credentialRef: string;
  terminalTheme?: TerminalTheme;
  createdAt?: string;
  updatedAt?: string;
}
export interface LocalForward {
  bindHost: string;
  bindPort: number;
  targetHost: string;
  targetPort: number;
}
export interface Group {
  id: string;
  name: string;
  parentId?: string;
}
export interface XshellImportPreview {
  source?: "xshell" | "openshell";
  token: string;
  entries: { id: string; folder: string; session: Session; warning?: string }[];
  skipped: string[];
}
export interface XshellImportResult {
  imported: number;
  skipped: number;
}
export interface Ref {
  tabId: string;
  sessionId: string;
  generation: number;
}
export interface Tab {
  id: string;
  session: Session;
  ref: Ref | null;
  status: "connecting" | "connected" | "reconnecting" | "disconnected" | "error";
  manualDisconnected?: boolean;
  localFallbackPending?: boolean;
  everConnected?: boolean;
  hasUserInput?: boolean;
  hasExecutedAction?: boolean;
  retryCount?: number;
  home: string;
  cwd: string;
  cwdReported?: boolean;
  cloneCwd?: string;
  error: unknown;
}
export type Theme = "dark" | "light";
export type TerminalTheme = "follow" | "classic" | "dark" | "light";
export type DisconnectBehavior = "local" | "retain" | "close";
export type LocalShell = "powershell" | "pwsh" | "cmd" | "wsl";
export type QuickCommandLayout = "single" | "multi";
export type ZmodemDownloadMode = "ask" | "auto";
export type ZmodemConflictPolicy = "rename" | "overwrite" | "skip";
export type TerminalDropAction = "zmodem" | "sftp";
export interface QuickCommand {
  id: string;
  name: string;
  command: string;
  category: string;
  scope: "global" | "group" | "session";
  scopeId: string;
  mode?: "run" | "insert"; // Legacy persisted action.
  confirm: boolean;
}
export interface AIModel {
  id: string;
  name: string;
  contextWindow?: number;
}
export interface AIProvider {
  id: string;
  name: string;
  baseUrl: string;
  hasKey: boolean;
  models: AIModel[];
}
export type AIToolIcon = "terminal" | "folder-open" | "file-pen-line" | "file-text";
export type AIToolTitleKey = "terminalCommand" | "listDirectory" | "readFile" | "writeFile" | "processStart" | "processStatus" | "processOutput" | "processList" | "processTerminate" | "readFileRange" | "editFileBlock" | "searchFiles" | "searchFileContent" | "createFile" | "createDirectory" | "moveFile" | "deleteFile" | "changeFilePermissions" | "readFileChunk" | "uploadFile" | "downloadFile" | "transferStatus" | "systemOverview" | "systemDisk" | "systemProcesses" | "systemNetwork" | "dockerContainers" | "dockerImages" | "dockerStats" | "dockerInspect" | "dockerLogs" | "dockerContainerAction";
export type AIToolDetailArg = "command" | "path" | "process_id" | "transfer_id" | "container_id";
export interface AIToolPresentation {
  icon: AIToolIcon;
  titleKey: AIToolTitleKey;
  detailArg?: AIToolDetailArg;
}
export interface AIToolCall {
  id: string;
  type: string;
  function: { name: string; arguments: string };
  /** Localized presentation metadata supplied by the backend registry. */
  presentation?: AIToolPresentation;
}
export interface AIMessage {
  role: "user" | "assistant" | "tool" | "system";
  content: string;
  reasoning_content?: string;
  tool_calls?: AIToolCall[];
  tool_call_id?: string;
  /** Structured tool result status set by the backend (newer conversations). */
  status?: "success" | "failed" | "rejected" | "cancelled" | "unknown";
  exit_code?: number;
}
export interface AITargetBinding {
  sessionId: string;
  name: string;
  host: string;
  port: number;
  username: string;
}
export interface AIRuntimeSettings {
  autoCompact: boolean;
  compactThreshold: number;
  maxSteps: number;
  taskTimeoutMinutes: number;
  keepRecentTurns: number;
}
export interface AIContextStats {
  window: number;
  estimatedTokens: number;
  lastPromptTokens: number;
  compactionCount: number;
  isEstimate: boolean;
}
export interface AIConversation {
  id: string;
  title: string;
  providerId: string;
  modelId: string;
  mode: "review" | "auto";
  execution?: "independent" | "terminal";
  scope?: "global" | "terminal";
  scopeId?: string;
  targetNames: string[];
  targetSessionIds?: string[];
  targetBindings?: AITargetBinding[];
  messages: AIMessage[];
  summary?: string;
  compactedThrough?: number;
  compactionCount?: number;
  context?: AIContextStats;
  updatedAt: string;
}
export interface AIStartResponse {
  taskId: string;
  conversationId: string;
}
export interface AppState {
  aiSidebarMode?: "pinned" | "auto-hide";
  aiSidebarWidth?: number;
  workspaceSFTPWidth?: number;
  workspaceTerminalAIWidth?: number;
  aiVisible?: boolean;
  language?: import("./i18n/languages").Language;
  quickCommands?: QuickCommand[];
  quickCommandLayout?: QuickCommandLayout;
  autoCopySelection?: boolean;
  rightClickPaste?: boolean;
  confirmMultilinePaste?: boolean;
  logHighlights?: boolean;
  splitRatio?: number;
  sessionSidebarMode?: "pinned" | "auto-hide";
  sessionSidebarWidth?: number;
  sessionDetailsExpanded?: boolean;
  keepAliveSeconds?: number;
  autoReconnect?: boolean;
  maxReconnectAttempts?: number;
  showDisconnectReason?: boolean;
  disconnectBehavior?: DisconnectBehavior;
  localShell?: LocalShell;
  preserveTerminalHistory?: boolean;
  confirmActiveDisconnect?: boolean;
  zmodemDownloadMode?: ZmodemDownloadMode;
  zmodemConflictPolicy?: ZmodemConflictPolicy;
  zmodemAutoClose?: boolean;
  terminalDropAction?: TerminalDropAction;
  sessions: Session[];
  groups: Group[];
  fontSize: string;
  theme?: Theme;
  terminalTheme?: TerminalTheme;
  version: string;
}
export interface HostChallenge {
  id: string;
  address: string;
  fingerprint: string;
  previousFingerprint?: string;
  changed: boolean;
}
export interface ConnectResult {
  ref: Ref;
  home: string;
  challenge?: HostChallenge;
}
export interface SessionRequest {
  session: Session;
  secret: string;
  saveSecret: boolean;
}
export interface SFTPEntry {
  name: string;
  path: string;
  isDir: boolean;
  isSymlink: boolean;
  targetIsDir?: boolean;
  linkBroken?: boolean;
  size: number;
  modified: number;
  mode: string;
}
export interface SFTPPaths {
  local: string;
  remote: string;
}
export interface SFTPTransferRequest {
  direction: "upload" | "download";
  source: string;
  destination: string;
  overwrite: boolean;
  resume: boolean;
}

export interface SFTPTask {
  id: string;
  batchId?: string;
  ref: Ref;
  direction: "upload" | "download";
  source: string;
  destination: string;
  name: string;
  bytes: number;
  total: number;
  status: "queued" | "running" | "completed" | "failed" | "cancelled";
  overwrite: boolean;
  resume: boolean;
  error: string;
  created: number;
}

export interface SFTPDocument {
  path: string;
  content: string;
  revision: string;
  size: number;
}
interface SFTPSyncAction {
  relative: string;
  source: string;
  destination: string;
  operation: "copy" | "conflict" | "skip";
  reason: string;
  size: number;
}
export interface SFTPSyncPreview {
  direction: "upload" | "download";
  localDir: string;
  remoteDir: string;
  actions: SFTPSyncAction[];
  skipped: number;
  bytes: number;
}


export interface NativeZmodemReadiness {
  ready: boolean;
  code: string;
  message: string;
}
