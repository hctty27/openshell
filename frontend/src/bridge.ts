import { t } from "./i18n";
import { Call, Events } from "@wailsio/runtime";
import { installGlobalErrorDiagnostics, isTrackedBackendOperation, recordBackendOperation } from "./features/diagnostics/collector";
import type {
  AppState,
  SessionRequest,
  Session,
  Group,
  XshellImportPreview,
  XshellImportResult,
  Ref,
  ConnectResult,
  SFTPEntry,
  SFTPPaths,
  SFTPTask,
  SFTPDocument,
  SFTPSyncPreview,
} from "./types";
type Backend = {
  DiagnosticsSnapshot(): Promise<import("./features/diagnostics/types").DiagnosticsSnapshot>;
  DiagnosticsExport(): Promise<string>;
  DiagnosticsRecordBatch(events: import("./features/diagnostics/types").DiagnosticEvent[]): Promise<void>;
  AIProviders(): Promise<import("./types").AIProvider[]>;
  AIRuntimeSettings(): Promise<import("./types").AIRuntimeSettings>;
  AISaveRuntimeSettings(settings: import("./types").AIRuntimeSettings): Promise<void>;
  AISaveProvider(req: {provider: import("./types").AIProvider; apiKey: string}): Promise<import("./types").AIProvider>;
  AIDeleteProvider(id: string): Promise<void>;
  AITestProvider(req: {providerId: string; baseUrl: string; apiKey: string; model: string}): Promise<{latencyMs: number}>;
  AIConversations(): Promise<import("./types").AIConversation[]>;
  AISetConversationModel(conversationID: string, providerID: string, modelID: string): Promise<import("./types").AIConversation>;
  AIDeleteConversation(id: string): Promise<void>;
  AIContext(conversationID: string, providerID: string, modelID: string): Promise<import("./types").AIContextStats>;
  AICompactConversation(conversationID: string): Promise<import("./types").AIConversation>;
  AIStart(req: {conversationId: string; providerId: string; modelId: string; mode: "review" | "auto"; execution: "independent" | "terminal"; scopeId: string; text: string; targets: Ref[]}): Promise<import("./types").AIStartResponse>;
  AIStop(taskID: string): Promise<void>;
  AIApprove(approvalID: string, approved: boolean): Promise<void>;
  SFTPHome(ref: Ref): Promise<SFTPPaths>;
  GetTransferLocalDir(sessionID: string): Promise<string>;
  SaveTransferLocalDir(sessionID: string, path: string): Promise<void>;
  GetTransferDefaultLocalDir(): Promise<string>;
  SetTransferDefaultLocalDir(path: string): Promise<void>;
  SFTPChooseDirectory(): Promise<string>;
  SFTPList(ref: Ref, side: string, directory: string): Promise<SFTPEntry[]>;
  SFTPOperate(ref: Ref, side: string, operation: string, source: string, argument: string): Promise<void>;
  SFTPTransfer(ref: Ref, direction: string, source: string, destination: string, overwrite: boolean, resume: boolean): Promise<SFTPTask>;
  SFTPStartBatch(ref: Ref, requests: import("./types").SFTPTransferRequest[]): Promise<SFTPTask[]>;
  SFTPCancelBatch(ref: Ref, batchID: string): Promise<void>;
  SFTPConcurrency(): Promise<number>;
  SetSFTPConcurrency(value: number): Promise<void>;
  SFTPTransfers(ref: Ref): Promise<SFTPTask[]>;
  SFTPCancel(taskID: string): Promise<void>;
  SFTPReadRemoteText(ref: Ref, path: string): Promise<SFTPDocument>;
  SFTPReadRemoteTextRequest(ref: Ref, path: string, requestID: string): Promise<SFTPDocument>;
  SFTPCancelReadRemoteText(requestID: string): Promise<void>;
  SFTPSaveRemoteText(ref: Ref, path: string, revision: string, content: string): Promise<SFTPDocument>;
  SFTPPreviewSync(ref: Ref, direction: string, localDir: string, remoteDir: string): Promise<SFTPSyncPreview>;
  SFTPBatchChmod(ref: Ref, side: string, paths: string[], mode: string): Promise<number>;
  SFTPEnsureDirectory(ref: Ref, side: string, directory: string): Promise<void>;
  State(): Promise<AppState>;
  SetCloseGuardReady(ready: boolean): Promise<void>;
  QuitConfirmed(): Promise<void>;
  PreviewXshellImport(): Promise<XshellImportPreview>;
  PreviewSessionBackup(): Promise<XshellImportPreview>;
  ExportSessionBackup(): Promise<string>;
  ImportXshell(token: string, ids: string[], conflict: "skip" | "rename"): Promise<XshellImportResult>;
  SaveSession(req: SessionRequest): Promise<Session>;
  DuplicateSession(id: string): Promise<Session>;
  DeleteSession(id: string): Promise<void>;
  SaveGroup(group: Group): Promise<Group>;
  DeleteGroup(id: string): Promise<void>;
  SavePreference(key: string, value: string): Promise<void>;
  ChoosePrivateKey(): Promise<string>;
  Connect(
    tabID: string,
    sessionID: string,
    secret: string,
  ): Promise<ConnectResult>;
  TrustHost(id: string): Promise<void>;
  UpdateHostFingerprint(id: string, confirmed: boolean): Promise<void>;
  OpenTerminal(ref: Ref, cols: number, rows: number): Promise<void>;
  StartLocalTerminal(tabID: string, terminalID: string, shell: string, cols: number, rows: number): Promise<void>;
  WriteLocalTerminal(tabID: string, terminalID: string, data: string): Promise<void>;
  AcknowledgeLocalTerminalOutput(tabID: string, terminalID: string, sequence: number): Promise<void>;
  ResizeLocalTerminal(tabID: string, terminalID: string, cols: number, rows: number): Promise<void>;
  CloseLocalTerminal(tabID: string, terminalID: string): Promise<void>;
  WriteTerminal(ref: Ref, data: string): Promise<void>;
  AcknowledgeTerminalOutput(ref: Ref, sequence: number): Promise<void>;
  NativeZmodemInteractiveReadiness(ref: Ref): Promise<import("./types").NativeZmodemReadiness>;
  StartNativeZmodemInteractiveTransfer(ref: Ref, direction: "upload" | "upload-overwrite" | "download", localPath: string, remotePath: string): Promise<void>;
  StartNativeZmodemPassiveTransfer(ref: Ref, selectionId: number, direction: "upload" | "download", localPath: string): Promise<void>;
  StartZmodemTransfer(ref: Ref, selectionId: number, direction: "upload" | "download", localPaths: string[]): Promise<void>;
  TriggerZmodemUpload(ref: Ref, localPaths: string[]): Promise<void>;
  ResetNativeZmodemTerminal(ref: Ref): Promise<void>;
  CancelNativeZmodemSelection(ref: Ref, selectionId: number): Promise<void>;
  CheckNativeZmodemLocalDirectory(path: string): Promise<void>;
  CheckNativeZmodemRemote(ref: Ref, selectionId: number, direction: "upload" | "upload-overwrite" | "download", remotePath: string): Promise<void>;
  CancelNativeZmodemInteractiveTransfer(ref: Ref): Promise<void>;
  NativeZmodemChooseUploadFile(): Promise<string>;
  NativeZmodemChooseUploadFiles(sessionID: string, sessionName: string): Promise<string[]>;
  NativeZmodemChooseDownloadDir(sessionID: string, sessionName: string): Promise<string>;
  OpenLocalPath(path: string): Promise<void>;

  ZmodemLocalPlaces(): Promise<{ home: string; roots: string[] }>;
  ResizeTerminal(ref: Ref, cols: number, rows: number): Promise<void>;
  CancelConnecting(tabID: string): Promise<void>;
  Reconnect(tabID: string, sessionID: string): Promise<ConnectResult>;
  Disconnect(ref: Ref): Promise<void>;
  CloseTab(id: string): Promise<void>;
};
declare global {
  interface Window {
    go?: { main?: { App?: Backend } };
    runtime?: { EventsOn?: (name: string, callback: (payload: any) => void) => () => void };
  }
}

export const nativeDesktop = typeof window !== "undefined" &&
  typeof (window as Window & { chrome?: { webview?: { postMessage?: unknown } } })
    .chrome?.webview?.postMessage === "function";

const fixtureBackend = import.meta.env.DEV ? window.go?.main?.App : undefined;
export const desktop = nativeDesktop || Boolean(fixtureBackend);

export const api = new Proxy({} as Backend, {
  get: (_, name) => (...args: unknown[]) => {
    const methodName = String(name);
    const tracked = isTrackedBackendOperation(methodName);
    const started = tracked ? performance.now() : 0;
    let request: Promise<unknown>;
    if (fixtureBackend) {
      const method = fixtureBackend[name as keyof Backend];
      request = typeof method === "function"
        ? (method as (...values: unknown[]) => Promise<unknown>)(...args)
        : Promise.reject(new Error(`Unavailable browser fixture method: ${String(name)}`));
    } else {
      request = nativeDesktop
        ? Call.ByName(`main.App.${String(name)}`, ...args) as Promise<unknown>
        : Promise.reject(new Error(t("common:useThisFeatureInTheWindowsDesktopApp")));
    }
    if (!tracked) return request;
    return Promise.resolve(request).then(
      result => {
        recordBackendOperation(methodName, performance.now() - started, false);
        return result;
      },
      error => {
        recordBackendOperation(methodName, performance.now() - started, true);
        throw error;
      },
    );
  },
});

export function listen(name: string, callback: (payload: any) => void): () => void {
  if (fixtureBackend && window.runtime?.EventsOn) return window.runtime.EventsOn(name, callback);
  if (!nativeDesktop) return () => {};
  return Events.On(name, event => callback(event.data));
}
export { errorText } from "./i18n/errors";

installGlobalErrorDiagnostics();
