import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowDownToLine, ArrowUpDown, ArrowUpFromLine, Check, FolderOpen, RotateCcw, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { api, desktop, errorText, listen } from "../bridge";
import { decodeAppError } from "../i18n/errors";
import { requestTerminalFocus } from "../features/terminalFocus";
import {
  useNativeZmodemTransfers,
  zmodemRefKey,
  type NativeZmodemBatch,
} from "../features/transfers/useNativeZmodemTransfers";

/** Localizes coded backend errors and keeps plain messages unchanged. */
export function transferErrorText(error?: string): string {
  if (!error) return "";
  return decodeAppError(error) ? errorText(error) : error;
}
import { t } from "../i18n";
import type { Ref, SFTPTask, Tab } from "../types";
import { mergeTransferHistory } from "../features/transfers/transferHistory";
import { formatSize } from "../features/formatSize";

interface Props {
  tabs: Tab[];
  onNotice(error: unknown): void;
  nativeBatches?: Record<string, NativeZmodemBatch>;
  onCancelNative?(key: string, batch: NativeZmodemBatch): void;
  onOpenLocalPath?(path: string): void;
}

const refKey = zmodemRefKey;
const activeSftp = (task: SFTPTask) => task.status === "queued" || task.status === "running";

export default function TransferCenter({
  tabs,
  onNotice,
  nativeBatches: controlledNativeBatches,
  onCancelNative: controlledCancelNative,
  onOpenLocalPath: controlledOpenLocalPath,
}: Props) {
  useTranslation();
  const [open, setOpen] = useState(false);
  const ownedNative = useNativeZmodemTransfers({
    enabled: controlledNativeBatches === undefined,
    onNotice,
    errorText,
  });
  const nativeBatches = controlledNativeBatches ?? ownedNative.batches;
  const cancelNative = controlledCancelNative ?? ownedNative.cancelBatch;
  const openLocalPath = controlledOpenLocalPath ?? ownedNative.openLocalPath;

  const [sftpJobs, setSftpJobs] = useState<Record<string, SFTPTask>>({});
  const [sftpConcurrency, setSftpConcurrency] = useState(3);
  const [savingConcurrency, setSavingConcurrency] = useState(false);
  const panel = useRef<HTMLDivElement>(null);
  const liveRefs = tabs.filter(tab => tab.ref).map(tab => tab.ref!);
  const refIDs = liveRefs.map(refKey).sort().join("|");

  useEffect(() => {
    if (!desktop) return;
    let active = true;
    void api.SFTPConcurrency().then(value => {
      if (active && [1, 2, 3, 4, 6].includes(value)) setSftpConcurrency(value);
    }).catch(onNotice);
    return () => { active = false; };
  }, []);

  useEffect(() => {
    const offSftp = listen("sftp:transfer", (task: SFTPTask) => {
      if (!task?.id || !task.ref) return;
      setSftpJobs(previous => Object.fromEntries(
        mergeTransferHistory(Object.values(previous), [task]).map(item => [item.id, item]),
      ));
    });
    return () => {
      offSftp();
    };
  }, []);

  useEffect(() => {
    if (!desktop) return;
    let cancelled = false;
    for (const ref of liveRefs) {
      void api.SFTPTransfers(ref).then(tasks => {
        if (cancelled) return;
        setSftpJobs(previous => {
          const next = { ...previous };
          for (const task of tasks ?? []) {
            if (!next[task.id]) next[task.id] = task;
          }
          return Object.fromEntries(
            mergeTransferHistory([], Object.values(next)).map(item => [item.id, item]),
          );
        });
      }).catch(() => {});
    }
    return () => { cancelled = true; };
  }, [refIDs]);

  useEffect(() => {
    if (!open) return;
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      event.preventDefault();
      setOpen(false);
      requestTerminalFocus();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [open]);

  useEffect(() => {
    const dismiss = (event: PointerEvent) => {
      if (panel.current && !panel.current.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, []);

  useEffect(() => {
    const timer = window.setInterval(() => {
      setSftpJobs(previous => {
        const completed = Object.values(previous).filter(task => task.status === "completed");
        if (!completed.length) return previous;
        const next = { ...previous };
        for (const task of completed) delete next[task.id];
        return next;
      });
    }, 20000);
    return () => window.clearInterval(timer);
  }, []);

  const native = useMemo(() => Object.entries(nativeBatches)
    .filter(([key]) => liveRefs.some(ref => refKey(ref) === key))
    .map(([key, batch]) => ({ key, batch })), [nativeBatches, refIDs]);
  const sftp = useMemo(() => Object.values(sftpJobs)
    .filter(task => liveRefs.some(ref => refKey(ref) === refKey(task.ref)))
    .sort((a, b) => b.created - a.created), [sftpJobs, refIDs]);
  const running = native.filter(({ batch }) =>
    batch.status === "running" || batch.status === "cancelling").length +
    sftp.filter(activeSftp).length;
  const visibleSftp = [...sftp.filter(activeSftp), ...sftp.filter(task => !activeSftp(task))].slice(0, 30);
  const sftpGroupKey = (task: SFTPTask) => task.batchId
    ? refKey(task.ref) + ":batch:" + task.batchId : "single:" + task.id;
  const allByGroup = new Map<string, SFTPTask[]>();
  for (const task of sftp) {
    const key = sftpGroupKey(task);
    const group = allByGroup.get(key) ?? [];
    group.push(task);
    allByGroup.set(key, group);
  }
  const visibleByGroup = new Map<string, SFTPTask[]>();
  for (const task of visibleSftp) {
    const key = sftpGroupKey(task);
    const group = visibleByGroup.get(key) ?? [];
    group.push(task);
    visibleByGroup.set(key, group);
  }
  const groupedSftp = [...visibleByGroup].map(([key, tasks]) => ({
    key, tasks, allTasks: allByGroup.get(key) ?? tasks,
    batchId: tasks[0].batchId, ref: tasks[0].ref, direction: tasks[0].direction,
  }));
  const changeConcurrency = (next: number) => {
    const previous = sftpConcurrency;
    setSftpConcurrency(next);
    setSavingConcurrency(true);
    void api.SetSFTPConcurrency(next).catch(error => {
      setSftpConcurrency(previous);
      onNotice(error);
    }).finally(() => setSavingConcurrency(false));
  };
  const sessionName = (ref: Ref) =>
    tabs.find(tab => tab.ref && refKey(tab.ref) === refKey(ref))?.session.name ?? ref.sessionId;

  return (
    <div className="transfer-center" ref={panel}>
      <button type="button" className="transfer-center-toggle"
        title={t("sftp:transferQueue")} aria-label={t("sftp:transferQueue")}
        aria-expanded={open} onClick={() => {
          // Closing from the icon must not leave keyboard focus on the
          // button, or typing no longer reaches the terminal (B16).
          if (open) requestTerminalFocus();
          setOpen(!open);
        }}>
        <ArrowUpDown size={16} />
        {running > 0 && <span className="transfer-center-count">{running}</span>}
      </button>
      {open && (
        <section className="transfer-center-popover" aria-label={t("sftp:transferQueue")}>
          <header>
            <strong>{t("sftp:transferQueue")}</strong>
            <span>{t("sftp:transferActive", { count: running })}</span>
            <button type="button" aria-label={t("sftp:zmodemDialogClose")}
              onClick={() => { setOpen(false); requestTerminalFocus(); }}><X size={15} /></button>
          </header>
          <div className="transfer-center-list">
            {native.length === 0 && visibleSftp.length === 0 && (
              <p className="transfer-center-empty">{t("sftp:noTransfers")}</p>
            )}
            {native.map(({ key, batch }) => {
              const singleFile = batch.files.length <= 1 ? batch.files[0] : undefined;
              const isMulti = batch.files.length > 1;
              const total = isMulti ? batch.total : (singleFile?.total ?? batch.total);
              const bytes = isMulti ? batch.bytes : Math.max(batch.bytes, singleFile?.bytes ?? 0);
              // Wire completion is not remote confirmation. Never report 100%
              // until the backend has restored the shell and published the file.
              const percent = batch.status === "completed" ? 100 :
                total == null ? null : total === 0 ? 0 :
                  Math.min(99, Math.round(bytes / total * 100));
              const active = batch.status === "running" || batch.status === "cancelling";
              // A user cancellation is not an error; only show real failures.
              const batchError = batch.status === "cancelled" ? "" : transferErrorText(batch.error);
              const statusLabel = batch.status === "completed" ? t("sftp:completed") :
                batch.status === "failed" ? t("sftp:failed") :
                batch.status === "cancelled" ? t("sftp:cancelled") :
                batch.status === "cancelling" ? t("terminal:zmodemCancelling") :
                total !== null && bytes >= total ? t("sftp:zmodemWaitingForRemote") :
                percent === null ? t("sftp:running") : percent + "%";
              const titleText = isMulti
                ? `ZMODEM · ${batch.files.length} ${t("sftp:batchFiles")}`
                : (singleFile?.name || t("sftp:zmodemRemoteFile")) + (batch.overwrite ? " · " + t("sftp:zmodemOverwriteMode") : "");
              const folderTarget = batch.direction === "download" ? (batch.lastSavedPath || batch.localDir || "") : "";
              return (
                <article key={"native-" + key} className="transfer-center-job">
                  <div className="transfer-center-line">
                    {batch.direction === "download" ? <ArrowDownToLine size={15}/> : <ArrowUpFromLine size={15}/>}
                    <strong title={titleText}>{titleText}</strong>
                    <span className="transfer-center-session" title={sessionName(batch.ref)}>{sessionName(batch.ref)}</span>
                    {active ?
                      <button type="button" disabled={batch.status === "cancelling"}
                        title={t("sftp:cancelTransfer")} onClick={() => cancelNative(key, batch)}><X size={14}/></button> :
                      batch.status === "completed" ? (
                        <>
                          {folderTarget && (
                            <button type="button" title={t("sftp:openFolder")} aria-label={t("sftp:openFolder")}
                              onClick={() => openLocalPath(folderTarget)}>
                              <FolderOpen size={14} />
                            </button>
                          )}
                          <Check size={15}/>
                        </>
                      ) : <X size={15}/>}
                  </div>
                  <div className={"transfer-center-bar" + (percent === null && active ? " indeterminate" : "")}
                    role="progressbar" aria-valuemin={0} aria-valuemax={percent === null ? undefined : 100}
                    aria-valuenow={percent === null ? undefined : percent}>
                    <div style={percent === null ? undefined : { width: String(percent) + "%" }}/>
                  </div>
                  <div className="transfer-center-metrics">
                    <span>{formatSize(bytes)} / {total == null ? t("sftp:transferUnknownProgress") : formatSize(total)}
                      {batch.speed && active ? " · " + batch.speed : ""}</span>
                    <span title={batchError}>{statusLabel}</span>
                  </div>
                  {isMulti && (
                    <div className="transfer-center-terminal-files">
                      {batch.files.slice(0, 6).map((file, idx) => (
                        <div className="transfer-center-terminal-file" key={`${idx}-${file.name}`}>
                          <span title={file.name || t("sftp:zmodemRemoteFile")}>{file.name || t("sftp:zmodemRemoteFile")}</span>
                          <span>{file.total != null ? formatSize(file.total) : "—"}</span>
                          <span>
                            {file.status === "completed" ? t("sftp:completed") :
                              file.status === "skipped" ? t("sftp:zmodemSkipped") :
                              file.status === "declined" ? t("sftp:zmodemDeclined") :
                              file.status === "failed" ? t("sftp:failed") :
                              file.status === "cancelled" ? t("sftp:cancelled") :
                              file.status === "running" && file.total != null
                                ? `${Math.min(99, file.total === 0 ? 0 : Math.round(file.bytes / file.total * 100))}%`
                                : file.status === "running" ? t("sftp:running") : t("sftp:queued")}
                          </span>
                        </div>
                      ))}
                      {batch.files.length > 6 && (
                        <div className="transfer-center-terminal-more">
                          +{batch.files.length - 6} {t("sftp:moreItems")}
                        </div>
                      )}
                    </div>
                  )}
                  {batchError && <div className="transfer-center-terminal-error" title={batchError}>{batchError}</div>}
                </article>
              );
            })}
            {groupedSftp.map(group => {
              const active = group.allTasks.filter(activeSftp).length;
              const completed = group.allTasks.filter(task => task.status === "completed").length;
              const totalKnown = group.allTasks.every(task => task.total > 0 || task.status === "completed");
              const totalBytes = group.allTasks.reduce((sum, task) => sum + task.total, 0);
              const doneBytes = group.allTasks.reduce((sum, task) => sum + task.bytes, 0);
              const percent = totalKnown && totalBytes > 0
                ? Math.min(100, Math.round(doneBytes / totalBytes * 100))
                : totalKnown && active === 0 ? 100 : null;
              return (
                <div className="transfer-center-sftp-group" key={group.key}>
                  {group.batchId && group.allTasks.length > 1 && (
                    <div className="transfer-center-sftp-batch">
                      <div className="transfer-center-line">
                        {group.direction === "upload" ? <ArrowUpFromLine size={15}/> : <ArrowDownToLine size={15}/>}
                        <strong>SFTP · {group.allTasks.length} {t("sftp:batchFiles")}</strong>
                        <span className="transfer-center-session" title={sessionName(group.ref)}>{sessionName(group.ref)}</span>
                        {active > 0 && <button type="button" title={t("sftp:cancelBatch")}
                          aria-label={t("sftp:cancelBatch")}
                          onClick={() => void api.SFTPCancelBatch(group.ref, group.batchId!).catch(onNotice)}><X size={14}/></button>}
                      </div>
                      <div className={"transfer-center-bar" + (percent == null && active > 0 ? " indeterminate" : "")}
                        role="progressbar" aria-valuemin={0} aria-valuemax={100}
                        aria-valuenow={percent == null ? undefined : percent}>
                        <div style={percent == null ? undefined : {width: percent + "%"}}/>
                      </div>
                      <div className="transfer-center-metrics">
                        <span>{completed} / {group.allTasks.length} {t("sftp:batchCompleted")}</span>
                        <span>{percent == null ? t("sftp:transferUnknownProgress") : percent + "%"}</span>
                      </div>
                    </div>
                  )}
                  {group.tasks.map(task => {
              const percent = task.total > 0 ?
                Math.max(0, Math.min(100, Math.round(task.bytes / task.total * 100))) : null;
              return (
                <article key={task.id} className="transfer-center-job">
                  <div className="transfer-center-line">
                    {task.direction === "upload" ? <ArrowUpFromLine size={15} /> : <ArrowDownToLine size={15} />}
                    <strong title={task.name}>{task.name}</strong>
                    <span className="transfer-center-session" title={sessionName(task.ref)}>{sessionName(task.ref)}</span>
                    {activeSftp(task) ?
                      <button type="button" title={t("sftp:cancelTransfer")}
                        onClick={() => void api.SFTPCancel(task.id).catch(onNotice)}><X size={14} /></button> :
                    task.status === "failed" || task.status === "cancelled" ?
                      <button type="button" title={t("sftp:resumeTransfer")} onClick={() =>
                        void api.SFTPTransfer(task.ref, task.direction, task.source,
                          task.destination, task.overwrite, true).catch(onNotice)
                      }><RotateCcw size={14} /></button> : <Check size={15} />}
                  </div>
                  <div className={`transfer-center-bar ${percent == null && activeSftp(task) ? "indeterminate" : ""}`}
                    role="progressbar" aria-valuemin={0} aria-valuemax={percent == null ? undefined : 100}
                    aria-valuenow={percent == null ? undefined : percent}>
                    <div style={percent == null ? undefined : { width: `${percent}%` }} />
                  </div>
                  <div className="transfer-center-metrics">
                    <span title={task.error ? errorText(task.error) : undefined}>
                      {formatSize(task.bytes)} / {task.total > 0 ? formatSize(task.total) : "—"}
                    </span>
                    <span>{percent == null ? t(`sftp:${task.status}`) : `${percent}%`}</span>
                  </div>
                  {task.error && task.status === "failed" &&
                    <div className="transfer-center-terminal-error" title={errorText(task.error)}>{errorText(task.error)}</div>}
                </article>
              );
                  })}
                </div>
              );
            })}
          </div>
          <footer className="transfer-center-settings">
            <label>
              {t("sftp:concurrencyLabel")}
              <select aria-label={t("sftp:concurrencyLabel")} value={sftpConcurrency}
                disabled={savingConcurrency} onChange={event => changeConcurrency(Number(event.target.value))}>
                {[1,2,3,4,6].map(value => <option value={value} key={value}>{value}</option>)}
              </select>
            </label>
            <span title={t("sftp:concurrencyHint")}>{t("sftp:concurrencyHint")}</span>
          </footer>
        </section>
      )}
    </div>
  );
}
