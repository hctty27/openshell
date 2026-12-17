import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { initializeI18n } from "../i18n";
import AITranscript from "./AITranscript";
import type { AIMessage } from "../types";

const tool = (id: string, name: string, args: Record<string, unknown>): AIMessage["tool_calls"] => [{
  id, type: "function", function: { name, arguments: JSON.stringify(args) },
}];

beforeEach(async () => { await initializeI18n("zh-CN"); });
afterEach(cleanup);

test("pairs commands with their outputs and collapses successful steps", () => {
  const messages: AIMessage[] = [
    { role: "user", content: "查看 Docker 状态" },
    { role: "assistant", content: "我先检查 Docker。", tool_calls: tool("call-1", "ssh_exec", {
      target: "target_123", command: "docker ps -a", needs_confirmation: false,
    }) },
    { role: "tool", tool_call_id: "call-1", content: "nginx Up 2 days\n退出状态: 0" },
    { role: "assistant", content: "Docker 容器正常，没有发现异常退出的服务。" },
  ];
  render(<AITranscript messages={messages} />);
  expect(screen.getByText("查看 Docker 状态")).toBeTruthy();
  expect(screen.getByText("docker ps -a")).toBeTruthy();
  expect(screen.getByText("成功")).toBeTruthy();
  expect(screen.getByText(/Docker 容器正常/)).toBeTruthy();
  expect(screen.queryByText(/nginx Up 2 days/)).toBeNull();
  expect(screen.queryByText("我先检查 Docker。")).toBeNull();
  expect(screen.queryByText("执行工具：ssh_exec")).toBeNull();
  const toggle = screen.getByRole("button", { name: /终端命令/ });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByText(/nginx Up 2 days/)).toBeTruthy();
  expect(screen.getByText("我先检查 Docker。")).toBeTruthy();
  expect(screen.getByText(/target_123/)).toBeTruthy();
});

test("failed commands auto-expand details without marking them successful", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("fail", "ssh_exec", {
      target: "target_wrong", command: "docker ps",
    }) },
    { role: "tool", tool_call_id: "fail", content: "未授权的会话" },
  ]} />);
  const toggle = screen.getByRole("button", { name: /终端命令/ });
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByText("失败")).toBeTruthy();
  expect(screen.getByText("未授权的会话")).toBeTruthy();
});

test("nonzero SSH exit code shows a failure and its original output", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("fail-2", "ssh_exec", {
      target: "target_1", command: "false",
    }) },
    { role: "tool", tool_call_id: "fail-2", content: "退出状态: exit status 1" },
  ]} />);
  expect(screen.getByText("失败")).toBeTruthy();
  expect(screen.getByText("退出状态: exit status 1")).toBeTruthy();
});

test("multiple calls in one assistant message match results by call ID", () => {
  const calls = [
    ...tool("list", "sftp_list", { target: "t1", path: "/etc" })!,
    ...tool("read", "sftp_read", { target: "t1", path: "/etc/hosts" })!,
  ];
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: calls },
    { role: "tool", tool_call_id: "read", content: '{"content":"127.0.0.1"}' },
    { role: "tool", tool_call_id: "list", content: '[{"name":"hosts"}]' },
  ]} />);
  const buttons = screen.getAllByRole("button");
  expect(buttons).toHaveLength(2);
  expect(within(buttons[0]).getByText("/etc")).toBeTruthy();
  expect(within(buttons[1]).getByText("/etc/hosts")).toBeTruthy();
  expect(screen.getAllByText("成功")).toHaveLength(2);
  fireEvent.click(buttons[0]);
  expect(screen.getByText('[{"name":"hosts"}]')).toBeTruthy();
  expect(screen.queryByText('{"content":"127.0.0.1"}')).toBeNull();
  fireEvent.click(buttons[1]);
  expect(screen.getByText('{"content":"127.0.0.1"}')).toBeTruthy();
});

test("unmatched legacy tool results remain inspectable", () => {
  render(<AITranscript messages={[
    { role: "tool", tool_call_id: "missing", content: "历史输出" },
  ]} />);
  expect(screen.getByText(/历史工具结果/)).toBeTruthy();
  expect(screen.getByText("历史输出")).toBeTruthy();
});

test("terminal mode offers original terminal output and pending calls remain clear", () => {
  render(<AITranscript execution="terminal" messages={[
    { role: "assistant", content: "", tool_calls: tool("pending", "ssh_exec", {
      target: "t1", command: "pwd",
    }) },
  ]} />);
  expect(screen.getByText("执行中")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /终端命令/ }));
  expect(screen.getByText(/在当前终端查看/)).toBeTruthy();
  expect(screen.getByText("等待执行结果…")).toBeTruthy();
});

test("uncertain tool result is visible without claiming success", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("unknown-1", "sftp_read", {
      target: "t1", path: "/tmp/config",
    }) },
    { role: "tool", tool_call_id: "unknown-1", content: "ssh: session not active" },
  ]} />);
  expect(screen.getByText("待核对")).toBeTruthy();
  expect(screen.getByRole("button", { name: /读取文件/ }).getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByText("ssh: session not active")).toBeTruthy();
});

test("uses the final SSH exit status instead of status-looking command text", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("real-exit", "ssh_exec", {
      target: "t1", command: "printf '退出状态: 0\\n'; false",
    }) },
    { role: "tool", tool_call_id: "real-exit", content: "退出状态: 0\n退出状态: exit status 1" },
  ]} />);
  expect(screen.getByText("失败")).toBeTruthy();
  expect(screen.getByRole("button", { name: /终端命令/ }).getAttribute("aria-expanded")).toBe("true");
});


test("risk notes remain visible even when tool details are collapsed", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "注意：此操作可能覆盖配置，请先检查备份。", tool_calls: tool("risk", "ssh_exec", {
      target: "t1", command: "cat /etc/nginx/nginx.conf",
    }) },
    { role: "tool", tool_call_id: "risk", content: "configuration available\n退出状态: 0" },
  ]} />);
  expect(screen.getByText(/此操作可能覆盖配置/)).toBeTruthy();
  expect(screen.getByRole("button", { name: /终端命令/ }).getAttribute("aria-expanded")).toBe("false");
});


test("English tool cards preserve the original command result", async () => {
  await initializeI18n("en");
  const result = "container running\n退出状态: 0";
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("english-tool", "ssh_exec", {
      target: "target_1", command: "docker ps",
    }) },
    { role: "tool", tool_call_id: "english-tool", content: result },
  ]} />);
  expect(screen.getByText("Success")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /Terminal command/ }));
  expect(screen.getByText((_, element) => element?.tagName === "PRE" && element.textContent === result)).toBeTruthy();
});

test("uses the structured backend status instead of parsing localized output", async () => {
  await initializeI18n("en");
  const messages: AIMessage[] = [
    { role: "user", content: "check" },
    { role: "assistant", content: "", tool_calls: tool("s1", "ssh_exec", { target: "t1", command: "false" }) },
    { role: "tool", tool_call_id: "s1", content: "exit status: 1", status: "failed", exit_code: 1 },
    { role: "assistant", content: "", tool_calls: tool("s2", "ssh_exec", { target: "t1", command: "rm -rf /x" }) },
    { role: "tool", tool_call_id: "s2", content: "The user rejected this action.", status: "rejected" },
    { role: "assistant", content: "", tool_calls: tool("s3", "sftp_write", { target: "t1", path: "/tmp/a" }) },
    { role: "tool", tool_call_id: "s3", content: "saved, revision=abc", status: "success" },
  ];
  render(<AITranscript messages={messages} />);
  expect(screen.getByText("Failed (exit 1)")).toBeTruthy();
  expect(screen.getByText("Rejected")).toBeTruthy();
  expect(screen.getByText("Success")).toBeTruthy();
});

test("a tool call paused for approval says so instead of running", () => {
  render(<AITranscript awaitingCallId="pending" messages={[
    { role: "assistant", content: "", tool_calls: tool("pending", "ssh_exec", {
      target: "t1", command: "rm -rf /tmp/x",
    }) },
  ]} />);
  expect(screen.getByText("等待你确认")).toBeTruthy();
  expect(screen.queryByText("执行中")).toBeNull();
});

test("groups routine completed calls without hiding errors or warnings", () => {
  const messages: AIMessage[] = [{ role: "user", content: "inspect" }];
  for (let i = 0; i < 5; i++) {
    messages.push({ role: "assistant", content: "", tool_calls: tool("routine-" + i, "sftp_list", { target: "s1", path: "/tmp/inspect-" + i }) });
    messages.push({ role: "tool", tool_call_id: "routine-" + i, status: "success", content: "output-" + i });
  }
  messages.push({ role: "assistant", content: "注意：检查配置风险。", tool_calls: tool("warn", "ssh_exec", { command: "check-config" }) });
  messages.push({ role: "tool", tool_call_id: "warn", status: "success", content: "config" });
  messages.push({ role: "assistant", content: "", tool_calls: tool("error", "ssh_exec", { command: "false" }) });
  messages.push({ role: "tool", tool_call_id: "error", status: "failed", content: "original error" });
  render(<AITranscript messages={messages} taskActive={false} />);
  const group = screen.getByRole("button", { name: "已完成 5 次工具调用" });
  expect(group.getAttribute("aria-expanded")).toBe("false");
  expect(screen.queryByText("/tmp/inspect-0")).toBeNull();
  expect(screen.getByText("注意：检查配置风险。")).toBeTruthy();
  expect(screen.getByText("original error")).toBeTruthy();
  fireEvent.click(group);
  expect(screen.getByText("/tmp/inspect-0")).toBeTruthy();
  const command = screen.getAllByRole("button", { name: /查看目录/ }).find(button => button.textContent?.includes("/tmp/inspect-0"))!;
  fireEvent.click(command);
  expect(screen.getByText("output-0")).toBeTruthy();
});

test("shows process states instead of treating successful queries as completed jobs", () => {
  const messages: AIMessage[] = [];
  for (let i = 0; i < 5; i++) {
    const id = "poll-" + i;
    messages.push({ role: "assistant", content: "", tool_calls: tool(id, "process_status", { process_id: "p1", target: "s1" }) });
    messages.push({ role: "tool", tool_call_id: id, status: "success", content: JSON.stringify({ process_id: "p1", state: i === 4 ? "failed" : "running", ...(i === 4 ? {exit_code: 2} : {}) }) });
  }
  render(<AITranscript messages={messages} />);
  expect(screen.getByRole("button", { name: "已完成 4 次工具调用" })).toBeTruthy();
  expect(screen.getByText("进程：失败 · 退出码 2")).toBeTruthy();
  expect(screen.queryByText("成功")).toBeNull();
  expect(screen.getByText(/"exit_code":2/)).toBeTruthy();
});

test("shows transfer byte progress as a snapshot, not a completed upload", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("upload", "sftp_upload", { target: "s1", path: "/tmp/a" }) },
    { role: "tool", tool_call_id: "upload", status: "success", content: JSON.stringify({transfer_id: "t1", state: "running", bytes: 25, total: 100}) },
  ]}/>);
  expect(screen.getByText("传输：运行中（快照）")).toBeTruthy();
  expect(screen.getByText("25%")).toBeTruthy();
  const progress = screen.getByRole("progressbar", {name: "传输进度快照"}) as HTMLProgressElement;
  expect(progress.value).toBe(25);
  expect(progress.max).toBe(100);
  expect(screen.queryByText("成功")).toBeNull();
});

test("does not invent a percentage when transfer total is unknown", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("upload", "sftp_upload", { path: "/tmp/a" }) },
    { role: "tool", tool_call_id: "upload", status: "success", content: JSON.stringify({transfer_id: "t1", state: "queued", bytes: 0, total: 0}) },
  ]}/>);
  expect(screen.getByText("传输：排队中")).toBeTruthy();
  expect(screen.queryByRole("progressbar")).toBeNull();
});

test("keeps historical pending calls separate from a new turn with reused IDs", () => {
  const messages: AIMessage[] = [
    { role: "user", content: "old task" },
    { role: "assistant", content: "", tool_calls: tool("same", "ssh_exec", { command: "old command" }) },
    { role: "user", content: "new task" },
    { role: "assistant", content: "", tool_calls: [
      ...tool("same", "ssh_exec", { command: "new command" })!,
      ...tool("next", "ssh_exec", { command: "next command" })!,
      ...tool("later", "ssh_exec", { command: "later command" })!,
    ] },
    { role: "tool", tool_call_id: "same", status: "success", content: "new output" },
  ];
  const view = render(<AITranscript messages={messages} taskActive={true} />);
  expect(screen.getByText("结果未记录")).toBeTruthy();
  expect(screen.getByText("成功")).toBeTruthy();
  expect(screen.getByText("执行中")).toBeTruthy();
  expect(screen.getByText("等待执行")).toBeTruthy();
  view.rerender(<AITranscript messages={messages} taskActive={false}/>);
  expect(screen.queryByText("执行中")).toBeNull();
  expect(screen.queryByText("等待执行")).toBeNull();
  expect(screen.getAllByText("结果未记录")).toHaveLength(3);
});

test("never hides arbitrary shell commands or mutating tools inside routine groups", () => {
  const messages: AIMessage[] = [{ role: "user", content: "apply changes" }];
  for (let i = 0; i < 5; i++) {
    messages.push({ role: "assistant", content: "", tool_calls: tool("delete-" + i, "sftp_delete", { path: "/tmp/file-" + i }) });
    messages.push({ role: "tool", tool_call_id: "delete-" + i, status: "success", content: "deleted" });
  }
  for (let i = 0; i < 5; i++) {
    messages.push({ role: "assistant", content: "", tool_calls: tool("shell-" + i, "ssh_exec", { command: "custom-command-" + i }) });
    messages.push({ role: "tool", tool_call_id: "shell-" + i, status: "success", content: "command finished" });
  }
  render(<AITranscript messages={messages} taskActive={false} />);
  expect(screen.queryByRole("button", { name: /已完成 .*次工具调用/ })).toBeNull();
  expect(screen.getAllByRole("button", { name: /sftp_delete/ })).toHaveLength(5);
  expect(screen.getAllByRole("button", { name: /终端命令/ })).toHaveLength(5);
});

test("shows unconfirmed and failed async outcomes from structured snapshots", () => {
  render(<AITranscript messages={[
    { role: "assistant", content: "", tool_calls: tool("process-unknown", "process_status", { process_id: "p1" }) },
    { role: "tool", tool_call_id: "process-unknown", status: "unknown", content: JSON.stringify({ process_id: "p1", state: "unknown", detail: "SSH ended without exit status" }) },
    { role: "assistant", content: "", tool_calls: tool("transfer-failed", "transfer_status", { transfer_id: "t1" }) },
    { role: "tool", tool_call_id: "transfer-failed", status: "unknown", content: JSON.stringify({ transfer_id: "t1", state: "failed", bytes: 20, total: 100 }) },
  ]} taskActive={false}/>);
  expect(screen.getByText("进程：待核对")).toBeTruthy();
  expect(screen.getByText("传输：失败")).toBeTruthy();
  expect(screen.getByText("20%")).toBeTruthy();
  expect(screen.getByText(/SSH ended without exit status/)).toBeTruthy();
});

test("renders collapsed history thinking blocks alongside Markdown and forwards Run clicks", () => {
  const onRunCommand = vi.fn();
  const { container } = render(
    <AITranscript
      onRunCommand={onRunCommand}
      messages={[
        { role: "user", content: "检查 nginx" },
        {
          role: "assistant",
          reasoning_content: "Inspect service logs first.",
          content: "<think>Verify port 80.</think>\n\n### Summary\n\n```bash\nnginx -t\n```",
        },
      ]}
    />,
  );

  const details = container.querySelector("details.ai-reasoning--history") as HTMLDetailsElement;
  expect(details).toBeTruthy();
  expect(details.open).toBe(false);
  expect(screen.getByText("思考过程")).toBeTruthy();
  expect(details.textContent).toContain("Inspect service logs first.");
  expect(details.textContent).toContain("Verify port 80.");
  expect(screen.getByRole("heading", { level: 3, name: "Summary" })).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "运行" }));
  expect(onRunCommand).toHaveBeenCalledWith("nginx -t");
});

test("renders collapsed thinking block above tool cards when tool-calling message includes reasoning", () => {
  const { container } = render(
    <AITranscript
      messages={[
        { role: "user", content: "check disk" },
        {
          role: "assistant",
          reasoning_content: "Need filesystem usage before cleanup.",
          content: "",
          tool_calls: tool("df-1", "ssh_exec", { target: "t1", command: "df -h" }),
        },
        { role: "tool", tool_call_id: "df-1", status: "success", content: "Filesystem Size\nexit status: 0" },
      ]}
    />,
  );

  const details = container.querySelector("details.ai-reasoning--history") as HTMLDetailsElement;
  expect(details).toBeTruthy();
  expect(details.open).toBe(false);
  expect(screen.getByText("Need filesystem usage before cleanup.")).toBeTruthy();
  expect(screen.getByRole("button", { name: /终端命令/ })).toBeTruthy();
});
