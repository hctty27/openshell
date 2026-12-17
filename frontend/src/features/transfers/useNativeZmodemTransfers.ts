import { useCallback, useEffect, useRef, useState } from "react";
import { api, listen } from "../../bridge";
import { t } from "../../i18n";
import { formatSize } from "../formatSize";
import { requestTerminalFocus } from "../terminalFocus";
import type { Ref } from "../../types";

export interface NativeZmodemFile {
  name: string;
  total: number | null;
  bytes: number;
  status: "queued" | "running" | "completed" | "skipped" | "declined" | "cancelled" | "failed";
  savedPath?: string;
}

export interface NativeZmodemBatch {
  id: string;
  ref: Ref;
  direction: "upload" | "download";
  overwrite?: boolean;
  status: "running" | "cancelling" | "completed" | "failed" | "cancelled";
  files: NativeZmodemFile[];
  activeFileIndex: number;
  error?: string;
  bytes: number;
  total: number | null;
  speed?: string;
  speedBps?: number;
  etaSeconds?: number | null;
  localDir?: string;
  lastSavedPath?: string;
  declinedCount?: number;
  skippedCount?: number;
  finishedAt?: number;
}

export const zmodemRefKey = (ref: Ref) => `${ref.tabId}:${ref.sessionId}:${ref.generation}`;

const TERMINAL_FILE_STATUSES = new Set<NativeZmodemFile["status"]>([
  "completed",
  "skipped",
  "declined",
  "cancelled",
  "failed",
]);

interface Options {
  enabled?: boolean;
  autoClose?: boolean;
  onNotice(error: unknown): void;
  errorText(error: unknown): string;
}

export function useNativeZmodemTransfers({
  enabled = true,
  autoClose = false,
  onNotice,
  errorText,
}: Options) {
  const [batches, setBatches] = useState<Record<string, NativeZmodemBatch>>({});
  const [dismissedOverlays, setDismissedOverlays] = useState<Record<string, boolean>>({});
  const nativeRate = useRef(new Map<string, { bytes: number; time: number; bps: number; speed?: string }>());
  const nativeLastSequence = useRef(new Map<string, number>());
  const nativeFinished = useRef(new Set<string>());
  const onNoticeRef = useRef(onNotice);
  const errorTextRef = useRef(errorText);
  onNoticeRef.current = onNotice;
  errorTextRef.current = errorText;

  useEffect(() => {
    if (!enabled) return;
    const offNativeBatch = listen("ssh:native-zmodem-batch", (event: {
      ref?: Ref;
      id?: string;
      sequence?: number;
      direction?: "upload" | "download";
      active: boolean;
      files?: { name: string; total?: number }[];
      error?: string;
      cancelled?: boolean;
      terminalSafe?: boolean;
      overwrite?: boolean;
      localDir?: string;
      lastSavedPath?: string;
      declinedCount?: number;
      skippedCount?: number;
    }) => {
      if (!event?.ref || !event.id) return;
      const key = zmodemRefKey(event.ref);
      const sequence = typeof event.sequence === "number" && Number.isSafeInteger(event.sequence) && event.sequence > 0
        ? event.sequence : 0;
      const latest = nativeLastSequence.current.get(key) ?? 0;
      if (sequence < latest) return;
      if (sequence > latest) nativeLastSequence.current.set(key, sequence);
      const identity = key + ":" + event.id;
      if (event.active && nativeFinished.current.has(identity)) return;
      if (!event.active) {
        nativeFinished.current.add(identity);
        while (nativeFinished.current.size > 512) {
          const oldest = nativeFinished.current.values().next().value;
          if (oldest === undefined) break;
          nativeFinished.current.delete(oldest);
        }
      }
      nativeRate.current.delete(key);
      if (event.active) {
        setDismissedOverlays(prev => (prev[key] ? { ...prev, [key]: false } : prev));
      }
      setBatches(previous => {
        if (event.active) {
          if (previous[key]?.id === event.id) return previous;
          const files: NativeZmodemFile[] = (event.files ?? []).map(file => ({
            name: file.name,
            total: typeof file.total === "number" ? file.total : null,
            bytes: 0,
            status: "queued",
          }));
          return {
            ...previous,
            [key]: {
              id: event.id!,
              ref: event.ref!,
              direction: event.direction === "download" ? "download" : "upload",
              overwrite: event.overwrite === true,
              status: "running",
              files,
              activeFileIndex: 0,
              bytes: 0,
              total: null,
              etaSeconds: null,
              localDir: event.localDir,
            },
          };
        }
        const existing = previous[key];
        if (!existing || existing.id !== event.id || (existing.status !== "running" && existing.status !== "cancelling")) {
          return previous;
        }
        const status: NativeZmodemBatch["status"] = event.cancelled ? "cancelled" : event.error ? "failed" : "completed";
        return {
          ...previous,
          [key]: {
            ...existing,
            status,
            error: event.error,
            etaSeconds: null,
            finishedAt: Date.now(),
            localDir: event.localDir ?? existing.localDir,
            lastSavedPath: event.lastSavedPath ?? existing.lastSavedPath,
            declinedCount: typeof event.declinedCount === "number" ? event.declinedCount : existing.declinedCount,
            skippedCount: typeof event.skippedCount === "number" ? event.skippedCount : existing.skippedCount,
            files: existing.files.map(file =>
              file.status === "queued" || file.status === "running" ||
              (event.error && existing.direction === "download" && file.status === "completed")
                ? {
                    ...file,
                    status: status === "completed" ? "completed" : status === "cancelled" ? "cancelled" : "failed",
                    bytes: status === "completed" && file.total != null ? Math.max(file.bytes, file.total) : file.bytes,
                  }
                : file,
            ),
          },
        };
      });
    });

    const offNativeFile = listen("ssh:native-zmodem-file", (event: {
      ref?: Ref;
      batchId?: string;
      kind: "start" | "progress" | "saved" | "completed" | "skipped" | "declined";
      index: number;
      name?: string;
      total?: number | null;
      processed?: number;
      savedPath?: string;
    }) => {
      if (!event?.ref || !event.batchId || !Number.isSafeInteger(event.index) || event.index < 0) return;
      const key = zmodemRefKey(event.ref);
      setBatches(previous => {
        const task = previous[key];
        if (!task || task.id !== event.batchId || (task.status !== "running" && task.status !== "cancelling")) {
          return previous;
        }
        const nextFiles = [...task.files];
        while (nextFiles.length <= event.index) {
          nextFiles.push({ name: "", total: null, bytes: 0, status: "queued" });
        }
        const file = nextFiles[event.index];
        const total = typeof event.total === "number" && Number.isSafeInteger(event.total) && event.total >= 0
          ? event.total : file.total;

        if (event.kind === "saved") {
          nextFiles[event.index] = {
            ...file,
            name: event.name || file.name,
            total,
            savedPath: event.savedPath || file.savedPath,
          };
          return {
            ...previous,
            [key]: {
              ...task,
              files: nextFiles,
              lastSavedPath: event.savedPath || task.lastSavedPath,
            },
          };
        }

        if (TERMINAL_FILE_STATUSES.has(file.status)) {
          return previous;
        }

        const processed = typeof event.processed === "number" && Number.isSafeInteger(event.processed) && event.processed >= 0
          ? event.processed : file.bytes;

        const nextStatus: NativeZmodemFile["status"] =
          event.kind === "completed" ? "completed"
          : event.kind === "skipped" ? "skipped"
          : event.kind === "declined" ? "declined"
          : "running";

        nextFiles[event.index] = {
          ...file,
          name: event.name || file.name,
          total,
          bytes: event.kind === "completed" && total != null
            ? Math.max(file.bytes, processed, total)
            : Math.max(file.bytes, processed),
          status: nextStatus,
        };
        return {
          ...previous,
          [key]: {
            ...task,
            files: nextFiles,
            activeFileIndex: event.kind === "start" || event.kind === "progress" ? event.index : task.activeFileIndex,
          },
        };
      });
    });

    const offNativeProgress = listen("ssh:native-zmodem-progress", (event: {
      ref?: Ref;
      batchId?: string;
      processed: number;
      total: number;
    }) => {
      if (!event?.ref || !event.batchId ||
        !Number.isSafeInteger(event.processed) || event.processed < 0 ||
        !Number.isSafeInteger(event.total) || event.total < 0 ||
        (event.total > 0 && event.processed > event.total)) {
        return;
      }
      const key = zmodemRefKey(event.ref);
      setBatches(previous => {
        const batch = previous[key];
        if (!batch || batch.id !== event.batchId || batch.status !== "running" ||
          event.processed < batch.bytes) {
          return previous;
        }
        const now = Date.now();
        const sample = nativeRate.current.get(key);
        let speed = sample?.speed;
        let speedBps = sample?.bps ?? 0;
        if (!sample || event.processed < sample.bytes) {
          nativeRate.current.set(key, { bytes: event.processed, time: now, bps: 0 });
        } else if (now - sample.time >= 250) {
          const instantBps = Math.max(0, (event.processed - sample.bytes) * 1000 / (now - sample.time));
          speedBps = sample.bps > 0 ? sample.bps * 0.6 + instantBps * 0.4 : instantBps;
          speed = formatSize(speedBps) + "/s";
          nativeRate.current.set(key, { bytes: event.processed, time: now, bps: speedBps, speed });
        }
        const nextTotal = event.total > 0 ? event.total : batch.total;
        const remaining = nextTotal != null && nextTotal > event.processed ? nextTotal - event.processed : 0;
        const etaSeconds = speedBps > 0 && remaining > 0 ? Math.max(1, Math.ceil(remaining / speedBps)) : null;
        return {
          ...previous,
          [key]: {
            ...batch,
            bytes: event.processed,
            total: nextTotal,
            speed,
            speedBps: speedBps > 0 ? speedBps : undefined,
            etaSeconds,
          },
        };
      });
    });

    const offDisconnected = listen("ssh:disconnected", (ref: Ref) => {
      if (!ref) return;
      const key = zmodemRefKey(ref);
      nativeRate.current.delete(key);
      setBatches(previous => {
        if (!previous[key]) return previous;
        const next = { ...previous };
        delete next[key];
        return next;
      });
      setDismissedOverlays(previous => {
        if (!previous[key]) return previous;
        const next = { ...previous };
        delete next[key];
        return next;
      });
    });

    return () => {
      offNativeBatch();
      offNativeFile();
      offNativeProgress();
      offDisconnected();
    };
  }, [enabled]);

  useEffect(() => {
    if (!enabled || !autoClose) return;
    const timers: number[] = [];
    for (const [key, batch] of Object.entries(batches)) {
      if (batch.status === "completed" && (batch.declinedCount ?? 0) === 0 && !dismissedOverlays[key]) {
        const timer = window.setTimeout(() => {
          setDismissedOverlays(prev => (prev[key] ? prev : { ...prev, [key]: true }));
        }, 1500);
        timers.push(timer);
      }
    }
    return () => {
      for (const timer of timers) window.clearTimeout(timer);
    };
  }, [enabled, autoClose, batches, dismissedOverlays]);

  useEffect(() => {
    if (!enabled) return;
    const timer = window.setInterval(() => {
      const now = Date.now();
      setBatches(previous => {
        const next = { ...previous };
        for (const [key, batch] of Object.entries(previous)) {
          if ((batch.status === "completed" || batch.status === "cancelled") &&
            (!batch.finishedAt || now - batch.finishedAt >= 15000)) {
            delete next[key];
          }
        }
        return Object.keys(next).length === Object.keys(previous).length ? previous : next;
      });
    }, 20000);
    return () => window.clearInterval(timer);
  }, [enabled]);

  const cancelBatch = useCallback((key: string, batch: NativeZmodemBatch) => {
    setBatches(previous => previous[key]?.id === batch.id ? ({
      ...previous, [key]: { ...previous[key], status: "cancelling" },
    }) : previous);
    requestTerminalFocus();
    void api.CancelNativeZmodemInteractiveTransfer(batch.ref).catch(error => {
      setBatches(previous => previous[key]?.id === batch.id && previous[key]?.status === "cancelling" ? ({
        ...previous,
        [key]: {
          ...previous[key],
          status: "failed",
          error: t("sftp:zmodemCancelUnconfirmed", { error: errorTextRef.current(error) }),
        },
      }) : previous);
      onNoticeRef.current(error);
    });
  }, []);

  const dismissOverlay = useCallback((key: string) => {
    setDismissedOverlays(prev => (prev[key] ? prev : { ...prev, [key]: true }));
    requestTerminalFocus();
  }, []);

  const openLocalPath = useCallback((path: string) => {
    if (!path) return;
    void api.OpenLocalPath(path).catch(error => onNoticeRef.current(error));
  }, []);

  return {
    batches,
    dismissedOverlays,
    cancelBatch,
    dismissOverlay,
    openLocalPath,
  };
}
