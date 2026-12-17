import { memo, useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { AlertCircle, CheckCircle2, ChevronDown, ChevronRight, Clock3, Layers, FilePenLine, FileText, FolderOpen, Terminal } from "lucide-react";
import type { AIMessage, AIToolCall } from "../types";
import { t } from "../i18n";
import { useTranslation } from "react-i18next";
import AIMarkdown from "./AIMarkdown";
import { splitThinkContent } from "../features/ai/thinkContent";

interface ToolStep {
  call: AIToolCall;
  result?: AIMessage;
}

type TranscriptEntry =
  | { kind: "message"; id: string; message: AIMessage }
  | { kind: "tools"; id: string; steps: ToolStep[]; note: string; reasoning?: string }
  | { kind: "orphan"; id: string; message: AIMessage };

function buildTranscript(messages: AIMessage[]): TranscriptEntry[] {
  const results = new Map<string, AIMessage[]>();
  let turn = 0;
  for (const message of messages) {
    if (message.role === "user") turn++;
    if (message.role !== "tool" || !message.tool_call_id) continue;
    const key = `${turn}:${message.tool_call_id}`;
    const bucket = results.get(key) ?? [];
    bucket.push(message);
    results.set(key, bucket);
  }

  const consumed = new Set<AIMessage>();
  const entries: TranscriptEntry[] = [];
  turn = 0;
  for (const [index, message] of messages.entries()) {
    if (message.role === "user") turn++;
    if (message.role === "system") continue;
    if (message.role === "tool") {
      if (!consumed.has(message)) {
        entries.push({ kind: "orphan", id: `orphan-${index}`, message });
      }
      continue;
    }
    if (message.role === "assistant" && message.tool_calls?.length) {
      const steps = message.tool_calls.map(call => {
        const result = results.get(`${turn}:${call.id}`)?.shift();
        if (result) consumed.add(result);
        return { call, result };
      });
      const split = splitThinkContent(message.content, message.reasoning_content);
      entries.push({
        kind: "tools",
        id: `tools-${index}`,
        steps,
        note: split.answer,
        reasoning: split.thinking || undefined,
      });
      continue;
    }
    if (message.content || (message.role === "assistant" && message.reasoning_content)) {
      entries.push({ kind: "message", id: `message-${index}`, message });
    }
  }

  // Tool responses may be emitted after other messages; render any unmatched
  // ones as collapsible legacy records rather than losing conversation data.
  const rendered = new Set<AIMessage>();
  return entries.filter(entry => {
    if (entry.kind !== "orphan") return true;
    if (consumed.has(entry.message) || rendered.has(entry.message)) return false;
    rendered.add(entry.message);
    return true;
  });
}

function toolArgs(call: AIToolCall): Record<string, unknown> {
  try {
    const value: unknown = JSON.parse(call.function.arguments);
    return value && typeof value === "object" && !Array.isArray(value)
      ? value as Record<string, unknown>
      : {};
  } catch {
    return {};
  }
}

function stringArg(value: unknown): string {
  return typeof value === "string" ? value : "";
}

type ToolState = "running" | "success" | "failed" | "unknown" | "interrupted" | "queued";
type JobSnapshot = {
  kind: "process" | "transfer";
  key: string;
  state: string;
  exitCode?: number;
  bytes?: number;
  total?: number;
};

const processStates = new Set(["starting", "running", "stopping", "succeeded", "failed", "cancelled", "unknown"]);
const transferStates = new Set(["queued", "running", "completed", "failed", "cancelled"]);

function jobSnapshot(step: ToolStep): JobSnapshot | undefined {
  if (!step.result || !["success", "failed", "unknown", "cancelled"].includes(step.result.status ?? "")) return;
  const name = step.call.function.name;
  const process = ["process_start", "process_status", "process_output", "process_terminate"].includes(name);
  const transfer = ["sftp_upload", "sftp_download", "transfer_status"].includes(name);
  if (!process && !transfer) return;
  try {
    const value = JSON.parse(step.result.content);
    const id = process ? value?.process_id : value?.transfer_id;
    if (typeof id !== "string" || !id || !(process ? processStates : transferStates).has(value?.state)) return;
    const snapshot: JobSnapshot = { kind: process ? "process" : "transfer", key: (process ? "p:" : "t:") + id, state: value.state };
    if (Number.isInteger(value.exit_code)) snapshot.exitCode = value.exit_code;
    if (transfer && Number.isFinite(value.bytes) && Number.isFinite(value.total) &&
      value.bytes >= 0 && value.total > 0 && value.bytes <= value.total) {
      snapshot.bytes = value.bytes;
      snapshot.total = value.total;
    }
    return snapshot;
  } catch { return; }
}

function jobStateLabel(state: string): string {
  switch (state) {
    case "starting": return t("ai:jobState_starting");
    case "running": return t("ai:jobState_running");
    case "stopping": return t("ai:jobState_stopping");
    case "succeeded": return t("ai:jobState_succeeded");
    case "completed": return t("ai:jobState_completed");
    case "failed": return t("ai:jobState_failed");
    case "cancelled": return t("ai:jobState_cancelled");
    case "queued": return t("ai:jobState_queued");
    default: return t("ai:jobState_unknown");
  }
}

function snapshotLabel(snapshot: JobSnapshot): string {
  return t(snapshot.kind === "process" ? "ai:processSnapshot" : "ai:transferSnapshot", {
    state: jobStateLabel(snapshot.state),
  }) + (snapshot.exitCode !== undefined ? ` · ${t("ai:jobExitCode", { code: snapshot.exitCode })}` : "");
}

const routineReadTools = new Set([
  "sftp_list", "process_status", "transfer_status",
  "system_overview", "system_disk", "system_processes", "system_network",
  "docker_containers", "docker_images", "docker_stats", "docker_inspect",
]);

function importantToolNote(note: string): boolean {
  return /警告|风险|注意|失败|异常|不可逆|丢失|谨慎|请确认|无法|已停止|warning|risk|caution|failed|error|irreversible|lost|confirm|unable|stopped/i.test(note);
}

type ToolEntry = Extract<TranscriptEntry, {kind: "tools"}>;
type DisplayEntry = TranscriptEntry | {kind: "collapsed"; id: string; entries: ToolEntry[]; count: number};

// Preserve warnings, unfinished calls and the latest observed state of each
// process/transfer in every user turn. Only routine completed calls are grouped.
function groupRoutineCalls(entries: TranscriptEntry[]): DisplayEntry[] {
  const latest = new Set<ToolStep>();
  let byHandle = new Map<string, ToolStep>();
  for (const entry of entries) {
    if (entry.kind === "message" && entry.message.role === "user") byHandle = new Map();
    if (entry.kind !== "tools") continue;
    for (const step of entry.steps) {
      const snapshot = jobSnapshot(step);
      if (!snapshot) continue;
      const previous = byHandle.get(snapshot.key);
      if (previous) latest.delete(previous);
      byHandle.set(snapshot.key, step);
      latest.add(step);
    }
  }
  const out: DisplayEntry[] = [];
  let run: ToolEntry[] = [];
  const flush = () => {
    const count = run.reduce((sum, entry) => sum + entry.steps.length, 0);
    if (count >= 4) out.push({kind: "collapsed", id: "routine-" + run[0].id, entries: run, count});
    else out.push(...run);
    run = [];
  };
  for (const entry of entries) {
    const routine = entry.kind === "tools" && !importantToolNote(entry.note) && entry.steps.every(step => {
      const snapshot = jobSnapshot(step);
      return routineReadTools.has(step.call.function.name) && !!step.result && toolState(step.call, step.result) === "success" && !latest.has(step) &&
        (!snapshot || !["failed", "cancelled", "unknown"].includes(snapshot.state));
    });
    if (routine && entry.kind === "tools") run.push(entry);
    else { flush(); out.push(entry); }
  }
  flush();
  return out;
}

const RoutineGroup = memo(function RoutineGroup({ count, children }: {count: number; children: ReactNode}) {
  const [expanded, setExpanded] = useState(false);
  const id = useId();
  return <div className="ai-step-routine">
    <button type="button" className="ai-step-routine-toggle" aria-expanded={expanded} aria-controls={id}
      onClick={() => setExpanded(value => !value)}>
      <Layers size={13} aria-hidden="true"/>
      <span>{t("ai:routineCalls", {count})}</span>
      {expanded ? <ChevronDown size={13} aria-hidden="true"/> : <ChevronRight size={13} aria-hidden="true"/>}
    </button>
    {expanded && <div id={id} className="ai-step-routine-content">{children}</div>}
  </div>;
});

function toolState(call: AIToolCall, result?: AIMessage): ToolState {
  if (!result) return "running";
  // Newer results carry a structured status from the backend; text matching
  // below is only kept for conversations saved by older versions.
  switch (result.status) {
    case "success": return "success";
    case "failed": case "rejected": case "cancelled": return "failed";
    case "unknown": return "unknown";
  }
  const output = result.content.trim();
  if (call.function.name === "ssh_exec") {
    // Use only the final exit-status line appended by the executor, not
    // a similarly worded string printed by the command itself.
    const status = output.match(/(?:^|\n)(?:退出状态|exit status):\s*(?:(?:Process exited with status|exit status)\s*)?(-?\d+)\s*$/i);
    if (status) return Number(status[1]) === 0 ? "success" : "failed";
  }

  if (/^(未授权|会话目标已过期|执行失败|终端执行失败|终端命令|命令长度无效|缺少文件修订号|AI 写入内容超过|文件超过|任务已取消|未知工具|invalid|error:)/i.test(output)) {
    return "failed";
  }
  if (call.function.name === "sftp_write") {
    return output.startsWith("保存成功") ? "success" : "unknown";
  }
  if (call.function.name === "sftp_list" || call.function.name === "sftp_read") {
    try {
      JSON.parse(output);
      return "success";
    } catch {
      return "unknown";
    }
  }
  return "unknown";
}

function toolTitle(call: AIToolCall): { label: string; detail: string } {
  const args = toolArgs(call);
  const presentation = call.presentation;
  if (presentation) {
    const detail = presentation.detailArg ? stringArg(args[presentation.detailArg]) : "";
    const fallbackDetail = call.function.name === "sftp_list" ? "/" :
      call.function.name === "ssh_exec" ? t("ai:invalidCommandArgs") :
        presentation.detailArg === "path" ? t("ai:unknownFilePath") : "";
    return {
      label: presentation.titleKey ? t(`ai:${presentation.titleKey}`) : call.function.name,
      detail: detail || fallbackDetail,
    };
  }

  // Conversations saved before tool presentation metadata was introduced
  // retain their original rendering.
  const path = stringArg(args.path);
  switch (call.function.name) {
    case "ssh_exec":
      return { label: t("ai:terminalCommand"), detail: stringArg(args.command) || t("ai:invalidCommandArgs") };
    case "sftp_list":
      return { label: t("ai:listDirectory"), detail: path || "/" };
    case "sftp_read":
      return { label: t("ai:readFile"), detail: path || t("ai:unknownFilePath") };
    case "sftp_write":
      return { label: t("ai:writeFile"), detail: path || t("ai:unknownFilePath") };
    default:
      return { label: call.function.name, detail: "" };
  }
}

function toolIcon(call: AIToolCall) {
  switch (call.presentation?.icon) {
    case "terminal": return Terminal;
    case "folder-open": return FolderOpen;
    case "file-pen-line": return FilePenLine;
    case "file-text": return FileText;
  }
  switch (call.function.name) {
    case "ssh_exec": return Terminal;
    case "sftp_list": return FolderOpen;
    case "sftp_write": return FilePenLine;
    default: return FileText;
  }
}

const AIToolCard = memo(function AIToolCard({ step, execution, note, awaitingApproval, pendingState = "running" }: {
  step: ToolStep;
  execution: "independent" | "terminal";
  note?: string;
  awaitingApproval?: boolean;
  pendingState?: "running" | "queued" | "interrupted";
}) {
  useTranslation("ai");
  const { call, result } = step;
  const snapshot = jobSnapshot(step);
  const state: ToolState = !result ? pendingState :
    snapshot?.state === "failed" ? "failed" :
    snapshot?.state === "unknown" ? "unknown" :
    snapshot?.state === "cancelled" ? "interrupted" :
    toolState(call, result);
  const showError = (state === "failed" && result?.status !== "cancelled") || state === "unknown" || state === "interrupted";
  const [expanded, setExpanded] = useState(showError);
  useEffect(() => { if (showError) setExpanded(true); }, [showError]);
  const title = toolTitle(call);
  const statusLabel = result?.status === "rejected" ? t("ai:toolRejected") :
    result?.status === "cancelled" ? t("ai:taskCancelled") :
    snapshot ? snapshotLabel(snapshot) :
    state === "interrupted" ? t("ai:toolInterrupted") :
    state === "queued" ? t("ai:toolQueued") :
    state === "success" ? t("ai:success") :
    state === "failed" ? (result?.exit_code !== undefined ? t("ai:failedWithExitCode", { code: result.exit_code }) : t("ai:failed")) : state === "running" ? t(awaitingApproval ? "ai:awaitingApproval" : "ai:inProgress") : t("ai:needsReview");
  const Icon = toolIcon(call);
  const snapshotComplete = snapshot?.state === "succeeded" || snapshot?.state === "completed";
  const StatusIcon = state === "failed" || state === "unknown" || state === "interrupted" || snapshot?.state === "cancelled" ? AlertCircle :
    state === "success" && (!snapshot || snapshotComplete) ? CheckCircle2 : Clock3;
  const id = useId();

  return (
    <div className={`ai-step-card ai-step-card--${state}${snapshot && !snapshotComplete && state === "success" ? " ai-step-card--observed" : ""}`}>
      <button type="button" className="ai-step-summary"
        aria-expanded={expanded} aria-controls={id}
        onClick={() => setExpanded(value => !value)}
        title={title.detail}>
        <Icon size={14} aria-hidden="true" className="ai-step-icon" />
        <span className="ai-step-label">
          <span className="ai-step-action">{title.label}</span>
          {title.detail && <code className="ai-step-command">{title.detail}</code>}
        </span>
        <span className="ai-step-status"><StatusIcon size={13} aria-hidden="true" />{statusLabel}</span>
        {expanded ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
      </button>
      {snapshot?.bytes !== undefined && snapshot.total !== undefined && (
        <div className="ai-step-transfer-progress">
          <progress aria-label={t("ai:transferProgressSnapshot")} value={snapshot.bytes} max={snapshot.total}/>
          <span>{Math.floor(snapshot.bytes / snapshot.total * 100)}%</span>
        </div>
      )}
      {expanded && (
        <div id={id} className="ai-step-detail">
          {note?.trim() && <p className="ai-step-note">{note.trim()}</p>}
          {call.function.name === "ssh_exec" && execution === "terminal" &&
            <p className="ai-step-hint">{t("ai:terminalExecutionHint")}</p>}
          <div className="ai-step-detail-heading">{t("ai:toolArguments")}</div>
          <pre>{call.function.arguments}</pre>
          <div className="ai-step-detail-heading">{t("ai:toolResult")}</div>
          <pre>{result?.content || (!result ? t(state === "interrupted" ? "ai:toolInterruptedDetail" : state === "queued" ? "ai:toolQueued" : "ai:waitingForResult") : t("ai:noOutput"))}</pre>
        </div>
      )}
    </div>
  );
});

const AssistantMessage = memo(function AssistantMessage({
  message,
  onRunCommand,
}: {
  message: AIMessage;
  onRunCommand?(command: string): void;
}) {
  useTranslation("ai");
  const split = useMemo(
    () => splitThinkContent(message.content, message.reasoning_content),
    [message.content, message.reasoning_content],
  );
  if (!split.thinking && !split.answer) return null;
  return (
    <>
      {split.thinking && (
        <details className="ai-reasoning ai-reasoning--history">
          <summary>{t("ai:thoughtProcess")}</summary>
          <pre>{split.thinking}</pre>
        </details>
      )}
      {split.answer && (
        <div className="ai-message ai-message--assistant">
          <AIMarkdown content={split.answer} onRunCommand={onRunCommand} />
        </div>
      )}
    </>
  );
});

export default memo(function AITranscript({ messages, execution = "independent", awaitingCallId, taskActive = true, onRunCommand }: {
  messages: AIMessage[];
  execution?: "independent" | "terminal";
  /** Tool call that is paused until the user approves or rejects it. */
  awaitingCallId?: string;
  /** False for saved/finished conversations, so missing results are not running. */
  taskActive?: boolean;
  onRunCommand?(command: string): void;
}) {
  useTranslation("ai");
  const entries = useMemo(() => buildTranscript(messages), [messages]);
  const display = useMemo(() => groupRoutineCalls(entries), [entries]);
  let lastUser = -1;
  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i];
    if (entry.kind === "message" && entry.message.role === "user") lastUser = i;
  }
  const currentEntries = new Set(entries.slice(lastUser + 1));
  const firstPending = entries.slice(lastUser + 1).flatMap(entry => entry.kind === "tools" ? entry.steps : []).find(step => !step.result);
  const renderTools = (entry: ToolEntry) => {
    const importantNote = importantToolNote(entry.note);
    return <div key={entry.id} className="ai-step-group" aria-label={t("ai:executionHistory")}>
      {entry.reasoning && (
        <details className="ai-reasoning ai-reasoning--history">
          <summary>{t("ai:thoughtProcess")}</summary>
          <pre>{entry.reasoning}</pre>
        </details>
      )}
      {importantNote && <p className="ai-step-warning">{entry.note}</p>}
      {entry.steps.map((step, index) => {
        const awaitingApproval = !!awaitingCallId && step.call.id === awaitingCallId && currentEntries.has(entry);
        const pendingState = !taskActive || !currentEntries.has(entry) ? "interrupted" :
          awaitingApproval || step === firstPending ? "running" : "queued";
        return <AIToolCard key={step.call.id || index} step={step} execution={execution}
          awaitingApproval={awaitingApproval} pendingState={pendingState}
          note={index === 0 && !importantNote ? entry.note : undefined} />;
      })}
    </div>;
  };
  return <>
    {display.map(entry => {
      if (entry.kind === "collapsed") return <RoutineGroup key={entry.id} count={entry.count}>{entry.entries.map(renderTools)}</RoutineGroup>;
      if (entry.kind === "tools") return renderTools(entry);
      if (entry.kind === "orphan") return <details key={entry.id} className="ai-step-orphan">
        <summary>{t("ai:previousToolResults")}</summary><pre>{entry.message.content}</pre>
      </details>;
      if (entry.message.role === "user") {
        return <div className="ai-message ai-message--user" key={entry.id}>
          <pre>{entry.message.content}</pre>
        </div>;
      }
      return <AssistantMessage key={entry.id} message={entry.message} onRunCommand={onRunCommand} />;
    })}
  </>;
});
