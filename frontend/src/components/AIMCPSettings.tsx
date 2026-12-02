import { useEffect, useState } from "react";
import { api, errorText } from "../bridge";
import { t } from "../i18n";
import { useDialogs } from "./DialogProvider";
import type { AIMCPServer } from "../types";

type Draft = AIMCPServer & { argsText: string; envText: string; toolsText: string };
const draftFrom = (s: AIMCPServer): Draft => ({
  ...s, argsText: JSON.stringify(s.args ?? []), envText: (s.env ?? []).join("\n"), toolsText: s.allowedTools.join("\n"),
});
const blank = (): Draft => draftFrom({ id: "", enabled: false, transport: "http", url: "", allowedTools: [] });
const lines = (s: string) => s.split(/\r?\n/).map(v => v.trim()).filter(Boolean);

function serialize(d: Draft): AIMCPServer {
  const base = { id: d.id.trim(), enabled: d.enabled, transport: d.transport || "http", protocolVersion: d.transport === "stdio" && d.protocolVersion === "2026-07-28" ? undefined : d.protocolVersion, allowedTools: lines(d.toolsText) };
  if (base.transport !== "stdio") return { ...base, url: d.url?.trim() ?? "", tokenEnv: d.tokenEnv?.trim() ?? "" };
  const args: unknown = JSON.parse(d.argsText);
  if (!Array.isArray(args) || args.some(v => typeof v !== "string")) throw new Error(t("settings:mcpArgsInvalid"));
  return { ...base, command: d.command?.trim() ?? "", args, env: lines(d.envText) };
}

export default function AIMCPSettings({ onDirtyChange }: { onDirtyChange?(dirty: boolean): void }) {
  const dialogs = useDialogs();
  const [items, setItems] = useState<Draft[]>([]);
  const [baseline, setBaseline] = useState("[]");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [error, setError] = useState("");
  const [success, setSuccess] = useState("");
  const dirty = JSON.stringify(items) !== baseline;
  useEffect(() => { onDirtyChange?.(dirty); }, [dirty, onDirtyChange]);
  useEffect(() => {
    let active = true;
    void api.AIMCPServers().then(result => {
      if (!active) return;
      const next = result.map(draftFrom);
      setItems(next); setBaseline(JSON.stringify(next));
    }).catch(err => { if (active) { setLoadFailed(true); setError(errorText(err)); } })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, []);
  const locked = loading || busy || loadFailed;
  const update = (i: number, patch: Partial<Draft>) => {
    setItems(current => current.map((item, index) => index === i ? { ...item, ...patch } : item));
    setSuccess("");
  };
  const save = async () => {
    if (locked || !dirty) return;
    setBusy(true); setError(""); setSuccess("");
    try {
      const next = items.map(serialize);
      await api.AISaveMCPServers(next);
      const normalized = next.map(draftFrom);
      setItems(normalized); setBaseline(JSON.stringify(normalized));
      setSuccess(t("settings:mcpSaved"));
    } catch (err) { setError(errorText(err)); } finally { setBusy(false); }
  };
  const test = async (d: Draft) => {
    if (locked) return;
    setBusy(true); setError(""); setSuccess("");
    try {
      const server = serialize(d);
      const confirmed = await dialogs.confirm({
        title: t("settings:testConnection"),
        description: t("settings:mcpTestWarning") + "\n" + (server.transport === "stdio" ? JSON.stringify([server.command, ...(server.args ?? [])]) : server.url),
        confirmLabel: t("settings:testConnection"),
        cancelLabel: t("common:cancel"),
        tone: "warning",
      });
      if (!confirmed) return;
      const result = await api.AITestMCPServer(server);
      setSuccess(t("settings:mcpTestSucceeded", { ms: result.latencyMs, tools: result.tools.join(", ") || "—" }));
    } catch (err) { setError(errorText(err)); } finally { setBusy(false); }
  };
  return <section className="settings-ai-runtime">
    <h4>MCP</h4>
    <p className="form-warning">{t("settings:mcpSecurityNote")}</p>
    {loading && <p className="muted small">{t("settings:aiLoading")}</p>}
    {items.map((d, i) => <fieldset key={i} disabled={locked} className="settings-ai-provider-form">
      <legend>{d.id || t("settings:mcpAdd")}</legend>
      <label>{t("settings:mcpId")}<input value={d.id} maxLength={64} onChange={e => update(i, { id: e.target.value })} /></label>
      <label>{t("settings:mcpTransport")}<select value={d.transport || "http"} onChange={e => update(i, { transport: e.target.value as AIMCPServer["transport"], protocolVersion: e.target.value === "stdio" && d.protocolVersion === "2026-07-28" ? undefined : d.protocolVersion })}>
        <option value="http">Streamable HTTP</option><option value="stdio">stdio</option>
      </select></label>
      <label>Protocol<select value={d.protocolVersion || "2025-11-25"} onChange={e => update(i, { protocolVersion: e.target.value as AIMCPServer["protocolVersion"] })}>
        <option value="2025-11-25">2025-11-25</option><option value="2025-06-18">2025-06-18</option>{d.transport !== "stdio" && <option value="2026-07-28">2026-07-28</option>}
      </select></label>
      <label className="settings-ai-runtime-row">{t("settings:mcpEnabled")}<input type="checkbox" className="settings-switch" checked={d.enabled} onChange={e => update(i, { enabled: e.target.checked })} /></label>
      {d.transport === "stdio" ? <>
        <label>{t("settings:mcpCommand")}<input value={d.command ?? ""} onChange={e => update(i, { command: e.target.value })} placeholder="C:\\Tools\\server.exe" /></label>
        <label>{t("settings:mcpArgs")}<textarea rows={3} value={d.argsText} onChange={e => update(i, { argsText: e.target.value })} /></label>
        <label>{t("settings:mcpEnv")}<textarea rows={2} value={d.envText} onChange={e => update(i, { envText: e.target.value })} /></label>
      </> : <>
        <label>URL<input value={d.url ?? ""} onChange={e => update(i, { url: e.target.value })} placeholder="https://example.com/mcp" /></label>
        <label>{t("settings:mcpTokenEnv")}<input value={d.tokenEnv ?? ""} onChange={e => update(i, { tokenEnv: e.target.value })} /></label>
      </>}
      <label>{t("settings:mcpTools")}<textarea rows={3} value={d.toolsText} onChange={e => update(i, { toolsText: e.target.value })} /></label>
      <div className="settings-ai-provider-actions">
        <button type="button" onClick={() => setItems(prev => prev.filter((_, index) => index !== i))}>{t("settings:mcpRemove")}</button>
        <button type="button" onClick={() => void test(d)}>{t("settings:testConnection")}</button>
      </div>
    </fieldset>)}
    {error && <p className="form-error" role="alert">{error}</p>}
    {success && <p className="form-success" role="status">{success}</p>}
    <div className="settings-ai-runtime-actions">
      <button type="button" disabled={locked || items.length >= 8} onClick={() => setItems(prev => [...prev, blank()])}>{t("settings:mcpAdd")}</button>
      <button type="button" className="primary" disabled={locked || !dirty} onClick={() => void save()}>{t("settings:saveProfile")}</button>
    </div>
  </section>;
}
