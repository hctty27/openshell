import { useEffect, useState } from "react";
import { FolderOpen } from "lucide-react";
import { api, desktop } from "../bridge";
import { t } from "../i18n";
import type { TerminalDropAction, ZmodemConflictPolicy, ZmodemDownloadMode } from "../types";

interface Props {
  logHighlights: boolean;
  onLogHighlights(enabled: boolean): void;
  autoCopySelection: boolean;
  onAutoCopySelection(enabled: boolean): void;
  rightClickPaste: boolean;
  onRightClickPaste(enabled: boolean): void;
  confirmMultilinePaste: boolean;
  onConfirmMultilinePaste(enabled: boolean): void;
  zmodemDownloadMode?: ZmodemDownloadMode;
  onZmodemDownloadMode?(mode: ZmodemDownloadMode): void;
  zmodemConflictPolicy?: ZmodemConflictPolicy;
  onZmodemConflictPolicy?(policy: ZmodemConflictPolicy): void;
  zmodemAutoClose?: boolean;
  onZmodemAutoClose?(enabled: boolean): void;
  terminalDropAction?: TerminalDropAction;
  onTerminalDropAction?(action: TerminalDropAction): void;
  onPreferenceError?(error: unknown): void;
}

export default function TerminalSettingsPanel(p: Props) {
  const downloadMode = p.zmodemDownloadMode ?? "ask";
  const conflictPolicy = p.zmodemConflictPolicy ?? "rename";
  const autoClose = p.zmodemAutoClose ?? false;
  const dropAction = p.terminalDropAction ?? "zmodem";

  const [downloadDir, setDownloadDir] = useState("");
  const [savingDir, setSavingDir] = useState(false);

  useEffect(() => {
    if (!desktop || downloadMode !== "auto") return;
    let active = true;
    void api.GetTransferDefaultLocalDir()
      .then(dir => { if (active) setDownloadDir(dir); })
      .catch(() => {});
    return () => { active = false; };
  }, [downloadMode]);

  const updateDefaultDir = async (directory: string) => {
    setSavingDir(true);
    try {
      await api.SetTransferDefaultLocalDir(directory);
      setDownloadDir(await api.GetTransferDefaultLocalDir());
    } catch (error) {
      p.onPreferenceError?.(error);
    } finally {
      setSavingDir(false);
    }
  };

  return (
    <section className="settings-panel" aria-labelledby="settings-terminal-title">
      <div className="settings-panel-heading">
        <h3 id="settings-terminal-title">{t("settings:terminal")}</h3>
        <p>{t("settings:terminalDescription")}</p>
      </div>
      <div className="settings-terminal-group">
        <label className="settings-toggle-row">
          <span className="settings-toggle-copy">
            <strong>{t("settings:logHighlights")}</strong>
            <small>{t("settings:logHighlightsDescription")}</small>
          </span>
          <input className="settings-switch" type="checkbox"
            aria-label={t("settings:logHighlights")}
            checked={p.logHighlights}
            onChange={(e) => p.onLogHighlights(e.target.checked)} />
        </label>
      </div>
      <div className="settings-terminal-group">
        <h4>{t("settings:terminalMouseActions")}</h4>
        <label className="settings-toggle-row">
          <span className="settings-toggle-copy">
            <strong>{t("settings:copySelectionAutomatically")}</strong>
            <small>{t("settings:copyTextToTheClipboardAfterSelectingIt")}</small>
          </span>
          <input
            className="settings-switch"
            type="checkbox"
            aria-label={t("settings:copySelectionAutomatically")}
            checked={p.autoCopySelection}
            onChange={(e) => p.onAutoCopySelection(e.target.checked)}
          />
        </label>
        <label className="settings-toggle-row">
          <span className="settings-toggle-copy">
            <strong>{t("settings:rightClickToPaste")}</strong>
            <small>{t("settings:rightClickInTheSshTerminalToPaste")}</small>
          </span>
          <input
            className="settings-switch"
            type="checkbox"
            aria-label={t("settings:rightClickToPaste")}
            checked={p.rightClickPaste}
            onChange={(e) => p.onRightClickPaste(e.target.checked)}
          />
        </label>
        {p.rightClickPaste && (
          <label className="settings-toggle-row settings-toggle-row--nested">
            <span className="settings-toggle-copy">
              <strong>{t("settings:confirmMultilinePaste")}</strong>
            </span>
            <input
              className="settings-switch"
              type="checkbox"
              aria-label={t("settings:confirmMultilinePaste")}
              checked={p.confirmMultilinePaste}
              onChange={(e) => p.onConfirmMultilinePaste(e.target.checked)}
            />
          </label>
        )}
      </div>
      <div className="settings-terminal-group">
        <h4>{t("settings:zmodemSection")}</h4>
        <div className="settings-control-row">
          <div className="settings-control-copy">
            <label htmlFor="settings-zmodem-download-mode">{t("settings:zmodemDownloadMode")}</label>
            <p>{t("settings:zmodemDownloadModeDescription")}</p>
          </div>
          <select
            id="settings-zmodem-download-mode"
            className="settings-control-select"
            value={downloadMode}
            onChange={e => p.onZmodemDownloadMode?.(e.target.value as ZmodemDownloadMode)}
          >
            <option value="ask">{t("settings:zmodemDownloadAsk")}</option>
            <option value="auto">{t("settings:zmodemDownloadAuto")}</option>
          </select>
        </div>
        {downloadMode === "auto" && (
          <div className="settings-control-row">
            <div className="settings-control-copy">
              <label htmlFor="settings-zmodem-default-dir">{t("settings:defaultTransferDirectory")}</label>
            </div>
            <div className="settings-directory-picker">
              <input
                id="settings-zmodem-default-dir"
                value={downloadDir}
                readOnly
                title={downloadDir}
              />
              <button
                type="button"
                aria-label={t("settings:chooseTransferDirectory")}
                disabled={savingDir}
                onClick={() => void api.SFTPChooseDirectory()
                  .then(dir => { if (dir) return updateDefaultDir(dir); })
                  .catch(err => p.onPreferenceError?.(err))}
              >
                <FolderOpen size={15} />
              </button>
              <button
                type="button"
                disabled={savingDir}
                onClick={() => void updateDefaultDir("")}
              >
                {t("settings:resetTransferDirectory")}
              </button>
            </div>
          </div>
        )}
        <div className="settings-control-row">
          <div className="settings-control-copy">
            <label htmlFor="settings-zmodem-conflict-policy">{t("settings:zmodemConflictPolicy")}</label>
            <p>{t("settings:zmodemConflictPolicyDescription")}</p>
          </div>
          <select
            id="settings-zmodem-conflict-policy"
            className="settings-control-select"
            value={conflictPolicy}
            onChange={e => p.onZmodemConflictPolicy?.(e.target.value as ZmodemConflictPolicy)}
          >
            <option value="rename">{t("settings:zmodemConflictRename")}</option>
            <option value="overwrite">{t("settings:zmodemConflictOverwrite")}</option>
            <option value="skip">{t("settings:zmodemConflictSkip")}</option>
          </select>
        </div>
        <div className="settings-control-row">
          <div className="settings-control-copy">
            <label htmlFor="settings-terminal-drop-action">{t("settings:terminalDropAction")}</label>
            <p>{t("settings:terminalDropActionDescription")}</p>
          </div>
          <select
            id="settings-terminal-drop-action"
            className="settings-control-select"
            value={dropAction}
            onChange={e => p.onTerminalDropAction?.(e.target.value as TerminalDropAction)}
          >
            <option value="zmodem">{t("settings:terminalDropZmodem")}</option>
            <option value="sftp">{t("settings:terminalDropSftp")}</option>
          </select>
        </div>
        <label className="settings-toggle-row">
          <span className="settings-toggle-copy">
            <strong>{t("settings:zmodemAutoClose")}</strong>
            <small>{t("settings:zmodemAutoCloseDescription")}</small>
          </span>
          <input
            className="settings-switch"
            type="checkbox"
            aria-label={t("settings:zmodemAutoClose")}
            checked={autoClose}
            onChange={e => p.onZmodemAutoClose?.(e.target.checked)}
          />
        </label>
      </div>
    </section>
  );
}
