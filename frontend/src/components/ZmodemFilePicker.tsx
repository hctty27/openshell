import { useEffect, useRef } from "react";
import { api, errorText, listen } from "../bridge";
import { decodeAppError } from "../i18n/errors";
import { requestTerminalFocus } from "../features/terminalFocus";
import type { Ref, ZmodemDownloadMode } from "../types";

type Direction = "upload" | "upload-overwrite" | "download";

interface IntentItem {
  ref: Ref;
  selectionId: number;
  direction: Direction;
  sessionName: string;
  queuedPaths?: string[];
  cancelled?: boolean;
}

interface Props {
  activeRef?: Ref;
  downloadMode?: ZmodemDownloadMode;
  onNotice(error: unknown): void;
  onClosed?(ref: Ref): void;
}

const refKey = (ref: Ref) => `${ref.tabId}:${ref.sessionId}:${ref.generation}`;

export default function ZmodemFilePicker({
  activeRef: _activeRef,
  downloadMode = "ask",
  onNotice,
  onClosed,
}: Props) {
  const downloadModeRef = useRef<ZmodemDownloadMode>(downloadMode);
  const onNoticeRef = useRef(onNotice);
  const onClosedRef = useRef(onClosed);
  downloadModeRef.current = downloadMode;
  onNoticeRef.current = onNotice;
  onClosedRef.current = onClosed;

  const queueRef = useRef<IntentItem[]>([]);
  const activeItemRef = useRef<IntentItem | null>(null);
  const processingRef = useRef(false);

  useEffect(() => {
    const startTransfer = (item: IntentItem, direction: "upload" | "download", paths: string[]) => {
      void api.StartZmodemTransfer(item.ref, item.selectionId, direction, paths).catch(err => {
        void api.CancelNativeZmodemSelection(item.ref, item.selectionId).catch(() => {});
        const coded = decodeAppError(err);
        if (coded?.code === "zmodemAbortedRecovered" && coded.detail?.includes("context canceled")) return;
        const text = errorText(err);
        if (text === "context canceled") return;
        if (text.includes("终端已安全恢复") && text.includes("context canceled")) return;
        onNoticeRef.current(err);
      });
    };

    const processQueue = async () => {
      if (processingRef.current) return;
      processingRef.current = true;
      try {
        while (queueRef.current.length > 0) {
          const item = queueRef.current.shift()!;
          if (item.cancelled) continue;
          activeItemRef.current = item;
          let handledDialog = false;
          try {
            if (item.direction === "download") {
              let dir = "";
              if (downloadModeRef.current === "auto") {
                try {
                  const candidate = await api.GetTransferDefaultLocalDir();
                  if (candidate) {
                    await api.CheckNativeZmodemLocalDirectory(candidate);
                    dir = candidate;
                  }
                } catch {
                  dir = "";
                }
              }
              if (!dir && !item.cancelled) {
                handledDialog = true;
                try {
                  dir = await api.NativeZmodemChooseDownloadDir(item.ref.sessionId, item.sessionName);
                } catch (err) {
                  if (!item.cancelled) {
                    void api.CancelNativeZmodemSelection(item.ref, item.selectionId).catch(() => {});
                    onNoticeRef.current(err);
                  }
                  continue;
                }
              }
              if (item.cancelled) continue;
              if (!dir) {
                void api.CancelNativeZmodemSelection(item.ref, item.selectionId).catch(() => {});
                continue;
              }
              startTransfer(item, "download", [dir]);
            } else if (item.queuedPaths && item.queuedPaths.length > 0) {
              startTransfer(item, "upload", item.queuedPaths);
            } else {
              handledDialog = true;
              let paths: string[] = [];
              try {
                paths = (await api.NativeZmodemChooseUploadFiles(item.ref.sessionId, item.sessionName)) ?? [];
              } catch (err) {
                if (!item.cancelled) {
                  void api.CancelNativeZmodemSelection(item.ref, item.selectionId).catch(() => {});
                  onNoticeRef.current(err);
                }
                continue;
              }
              if (item.cancelled) continue;
              if (!paths || paths.length === 0) {
                void api.CancelNativeZmodemSelection(item.ref, item.selectionId).catch(() => {});
                continue;
              }
              startTransfer(item, "upload", paths);
            }
          } finally {
            activeItemRef.current = null;
            if (handledDialog) {
              onClosedRef.current?.(item.ref);
              setTimeout(requestTerminalFocus, 0);
            }
          }
        }
      } finally {
        processingRef.current = false;
      }
    };

    const offNativeIntent = listen("ssh:native-zmodem-auto-intent", (event: {
      ref?: Ref;
      direction?: Direction;
      remotePath?: string;
      selectionId?: number;
      passive?: boolean;
      sessionName?: string;
      queuedPaths?: string[];
    }) => {
      if (!event?.ref || !Number.isSafeInteger(event.selectionId) || (event.selectionId ?? 0) <= 0 ||
        (event.direction !== "upload" && event.direction !== "upload-overwrite" && event.direction !== "download")) {
        return;
      }
      const key = refKey(event.ref);
      const selectionId = event.selectionId!;
      if (
        (activeItemRef.current && refKey(activeItemRef.current.ref) === key &&
          activeItemRef.current.selectionId === selectionId) ||
        queueRef.current.some(existing => refKey(existing.ref) === key && existing.selectionId === selectionId)
      ) {
        return;
      }
      const item: IntentItem = {
        ref: event.ref,
        selectionId,
        direction: event.direction,
        sessionName: event.sessionName ?? "",
        queuedPaths: Array.isArray(event.queuedPaths) && event.queuedPaths.length > 0 ? event.queuedPaths : undefined,
      };
      if (item.direction !== "download" && item.queuedPaths) {
        startTransfer(item, "upload", item.queuedPaths);
        return;
      }
      queueRef.current.push(item);
      void processQueue();
    });

    const offSelection = listen("ssh:native-zmodem-selection", (event: {
      ref?: Ref; selectionId?: number; active?: boolean;
    }) => {
      if (!event?.ref || event.active !== false || !event.selectionId) return;
      const key = refKey(event.ref);
      if (activeItemRef.current && refKey(activeItemRef.current.ref) === key &&
        activeItemRef.current.selectionId === event.selectionId) {
        activeItemRef.current.cancelled = true;
      }
      for (const item of queueRef.current) {
        if (refKey(item.ref) === key && item.selectionId === event.selectionId) {
          item.cancelled = true;
        }
      }
      queueRef.current = queueRef.current.filter(item => !item.cancelled);
    });

    const offDisconnected = listen("ssh:disconnected", (ref: Ref) => {
      if (!ref) return;
      const key = refKey(ref);
      if (activeItemRef.current && refKey(activeItemRef.current.ref) === key) {
        activeItemRef.current.cancelled = true;
      }
      for (const item of queueRef.current) {
        if (refKey(item.ref) === key) {
          item.cancelled = true;
        }
      }
      queueRef.current = queueRef.current.filter(item => !item.cancelled);
    });

    const offError = listen("ssh:native-zmodem-command-error", (event: { error?: string }) => {
      if (event?.error) onNoticeRef.current(event.error);
    });

    const offUnsupported = listen("ssh:native-zmodem-unsupported", (event: { ref?: Ref; error?: string }) => {
      if (event?.ref) {
        const key = refKey(event.ref);
        if (activeItemRef.current && refKey(activeItemRef.current.ref) === key) {
          activeItemRef.current.cancelled = true;
        }
        for (const item of queueRef.current) {
          if (refKey(item.ref) === key) item.cancelled = true;
        }
        queueRef.current = queueRef.current.filter(item => !item.cancelled);
      }
      if (event?.error) onNoticeRef.current(event.error);
    });

    return () => {
      offNativeIntent();
      offSelection();
      offDisconnected();
      offError();
      offUnsupported();
    };
  }, []);

  return null;
}
