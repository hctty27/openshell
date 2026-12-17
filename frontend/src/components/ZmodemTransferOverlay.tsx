import { ArrowDownToLine, ArrowUpFromLine, Check, FolderOpen, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { errorText } from "../bridge";
import { decodeAppError } from "../i18n/errors";
import { formatSize } from "../features/formatSize";
import type { NativeZmodemBatch } from "../features/transfers/useNativeZmodemTransfers";

interface Props {
  batch?: NativeZmodemBatch;
  dismissed: boolean;
  autoClose: boolean;
  onAutoCloseChange(enabled: boolean): void;
  onCancel(): void;
  onDismiss(): void;
  onOpenLocalPath(path: string): void;
}

function localizedError(error?: string): string {
  if (!error) return "";
  return decodeAppError(error) ? errorText(error) : error;
}

export default function ZmodemTransferOverlay({
  batch,
  dismissed,
  autoClose,
  onAutoCloseChange,
  onCancel,
  onDismiss,
  onOpenLocalPath,
}: Props) {
  const { t } = useTranslation(["sftp", "terminal", "common"]);
  if (!batch || dismissed) return null;

  const active = batch.status === "running" || batch.status === "cancelling";
  const singleFile = batch.files.length <= 1 ? batch.files[0] : undefined;
  const currentFile =
    batch.files[batch.activeFileIndex] ??
    batch.files.find(file => file.status === "running") ??
    batch.files[batch.files.length - 1] ??
    singleFile;

  const total = batch.files.length <= 1 ? (singleFile?.total ?? batch.total) : batch.total;
  const bytes = batch.files.length <= 1 ? Math.max(batch.bytes, singleFile?.bytes ?? 0) : batch.bytes;
  const percent =
    batch.status === "completed" ? 100
    : total == null ? null
    : total === 0 ? 0
    : Math.min(99, Math.round((bytes / total) * 100));

  const batchError = batch.status === "cancelled" ? "" : localizedError(batch.error);
  const completedFiles = batch.files.filter(f => f.status === "completed").length;
  const fileCounter = batch.files.length > 1
    ? (active
        ? `${Math.min(batch.activeFileIndex + 1, batch.files.length)} / ${batch.files.length}`
        : `${completedFiles} / ${batch.files.length}`)
    : "";

  const statusLabel =
    batch.status === "completed" ? t("sftp:completed")
    : batch.status === "failed" ? t("sftp:failed")
    : batch.status === "cancelled" ? t("sftp:cancelled")
    : batch.status === "cancelling" ? t("terminal:zmodemCancelling")
    : total !== null && bytes >= total ? t("sftp:zmodemWaitingForRemote")
    : percent === null ? t("sftp:running")
    : `${percent}%`;

  const folderTarget = batch.direction === "download" ? (batch.lastSavedPath || batch.localDir || "") : "";

  return (
    <section
      className="zmodem-transfer-card"
      role="region"
      aria-label={t(batch.direction === "download" ? "sftp:zmodemDialogDownload" : "sftp:zmodemDialogUpload")}
    >
      <header className="zmodem-transfer-card-header">
        {batch.direction === "download" ? <ArrowDownToLine size={15} /> : <ArrowUpFromLine size={15} />}
        <strong>{t(batch.direction === "download" ? "sftp:zmodemDialogDownload" : "sftp:zmodemDialogUpload")}</strong>
        {fileCounter && <span className="zmodem-transfer-card-count">{fileCounter}</span>}
        <button
          type="button"
          className="zmodem-transfer-card-close"
          aria-label={t("sftp:zmodemDialogClose")}
          title={t("sftp:zmodemDialogClose")}
          onClick={onDismiss}
        >
          <X size={14} />
        </button>
      </header>

      <div className="zmodem-transfer-card-file" title={currentFile?.name || t("sftp:zmodemRemoteFile")}>
        {currentFile?.name || t("sftp:zmodemRemoteFile")}
      </div>

      <div
        className={"transfer-center-bar" + (percent === null && active ? " indeterminate" : "")}
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={percent === null ? undefined : 100}
        aria-valuenow={percent === null ? undefined : percent}
      >
        <div style={percent === null ? undefined : { width: `${percent}%` }} />
      </div>

      <div className="transfer-center-metrics">
        <span>
          {formatSize(bytes)} / {total == null ? t("sftp:transferUnknownProgress") : formatSize(total)}
          {batch.speed && active ? ` · ${batch.speed}` : ""}
          {active && batch.etaSeconds != null ? ` · ${t("terminal:nativeZmodemETA", { seconds: batch.etaSeconds })}` : ""}
        </span>
        <span>{statusLabel}</span>
      </div>

      {batch.files.length > 1 && (
        <ul className="zmodem-transfer-card-files" aria-label={t("sftp:batchFiles")}>
          {batch.files.map((file, idx) => (
            <li key={`${idx}-${file.name}`} className={`zmodem-transfer-card-file-row is-${file.status}`}>
              <span title={file.name || t("sftp:zmodemRemoteFile")}>{file.name || t("sftp:zmodemRemoteFile")}</span>
              <span>
                {file.status === "completed" ? <Check size={12} /> :
                  file.status === "skipped" ? t("sftp:zmodemSkipped") :
                  file.status === "declined" ? t("sftp:zmodemDeclined") :
                  file.status === "failed" ? t("sftp:failed") :
                  file.status === "cancelled" ? t("sftp:cancelled") :
                  file.total != null ? `${Math.min(99, file.total === 0 ? 0 : Math.round((file.bytes / file.total) * 100))}%` :
                  file.status === "running" ? t("sftp:running") : t("sftp:queued")}
              </span>
            </li>
          ))}
        </ul>
      )}

      {batchError && (
        <div className="transfer-center-terminal-error" role="alert" title={batchError}>
          {batchError}
        </div>
      )}

      {!batchError && batch.status === "completed" && ((batch.declinedCount ?? 0) > 0 || (batch.skippedCount ?? 0) > 0) && (
        <div className="zmodem-transfer-card-note">
          {(batch.declinedCount ?? 0) > 0
            ? t("sftp:zmodemPartialDeclined", { count: batch.declinedCount ?? 0 })
            : t("sftp:zmodemSkippedCount", { count: batch.skippedCount ?? 0 })}
        </div>
      )}

      <footer className="zmodem-transfer-card-footer">
        <label className="zmodem-transfer-card-autoclose">
          <input
            type="checkbox"
            checked={autoClose}
            onChange={event => onAutoCloseChange(event.target.checked)}
          />
          <span>{t("sftp:zmodemDialogAutoClose")}</span>
        </label>
        <div className="zmodem-transfer-card-actions">
          {active ? (
            <button
              type="button"
              className="secondary"
              disabled={batch.status === "cancelling"}
              title={t("sftp:zmodemCancelHint")}
              onClick={onCancel}
            >
              {t("sftp:cancelTransfer")}
            </button>
          ) : (
            <>
              {batch.status === "completed" && folderTarget && (
                <button
                  type="button"
                  className="primary"
                  onClick={() => onOpenLocalPath(folderTarget)}
                >
                  <FolderOpen size={13} />
                  <span>{t("sftp:openFolder")}</span>
                </button>
              )}
              <button type="button" className="secondary" onClick={onDismiss}>
                {t("common:close")}
              </button>
            </>
          )}
        </div>
      </footer>
    </section>
  );
}
