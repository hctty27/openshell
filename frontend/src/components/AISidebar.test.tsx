import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { initializeI18n } from "../i18n";
import AISidebar from "./AISidebar";
import { api } from "../bridge";
import type { AIContextStats, AIConversation, Tab } from "../types";

const events = vi.hoisted(() => new Map<string, (data: any) => void>());

vi.mock("../bridge", () => ({
  api: {
    AIProviders: vi.fn(async () => []),
    AIConversations: vi.fn(async () => []),
    AIStart: vi.fn(async () => ({ taskId: "task-1", conversationId: "conversation-1" })),
    AIApprove: vi.fn(async (_approvalID: string, _approved: boolean) => {}),
    AIContext: vi.fn(async () => ({ window: 262144, estimatedTokens: 131072, lastPromptTokens: 128000, compactionCount: 1, isEstimate: true })),
    AICompactConversation: vi.fn(async () => oldConversation()),
  },
  errorText: (value: unknown) => String(value),
  listen: (name: string, callback: (data: any) => void) => {
    events.set(name, callback);
    return () => { events.delete(name); };
  },
}));

beforeEach(async () => { await initializeI18n("zh-CN"); });
afterEach(() => {
  cleanup();
  events.clear();
  window.localStorage.removeItem("openshell.ai.execution-mode.global");
  window.localStorage.removeItem("openshell.ai.execution-mode.terminal");
  vi.mocked(api.AIStart).mockClear();
});

test("only terminal AI adopts the compact workspace header", async () => {
  const props = { tabs: [connectedTab], active: connectedTab, pinned: true, isOpen: true, onTogglePin: vi.fn() };
  const globalView = render(<AISidebar {...props} />);
  const globalHeader = screen.getByRole("complementary", { name: "AI 助手" }).querySelector(".ai-header");
  expect(globalHeader?.classList.contains("workspace-panel-header")).toBe(false);
  expect(globalHeader?.querySelector("svg")).toBeTruthy();
  globalView.unmount();

  await act(async () => render(<AISidebar {...props} terminalScopeId="hk-server" />));
  const terminalHeader = screen.getByRole("complementary", { name: "终端 AI" }).querySelector(".ai-header");
  expect(terminalHeader?.classList.contains("workspace-panel-header")).toBe(true);
  expect(terminalHeader?.querySelector(".workspace-panel-dot")).toBeTruthy();
});

async function renderRunningAI(initiallyOpen = true) {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  const props = { tabs: [connectedTab], active: connectedTab, pinned: true, onTogglePin: vi.fn() };
  let view!: ReturnType<typeof render>;
  await act(async () => { view = render(<AISidebar {...props} isOpen={initiallyOpen} />); });
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "检查日志" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalled());
  return { ...view, props };
}

test("AI output follows only the active task and respects manual scrollback", async () => {
  await renderRunningAI();
  const node = screen.getByRole("complementary", { name: "AI 助手" })
    .querySelector<HTMLElement>(".ai-messages")!;
  Object.defineProperties(node, {
    scrollHeight: { configurable: true, value: 1200 },
    clientHeight: { configurable: true, value: 300 },
  });
  act(() => events.get("ai:delta")?.({ taskId: "another-task", text: "ignore" }));
  expect(node.textContent).not.toContain("ignore");
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "first" }));
  await waitFor(() => expect(node.scrollTop).toBe(1200));
  node.scrollTop = 200;
  fireEvent.scroll(node);
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "second" }));
  await waitFor(() => expect(node.textContent).toContain("second"));
  expect(node.scrollTop).toBe(200);
  node.scrollTop = 900;
  fireEvent.scroll(node);
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "third" }));
  await waitFor(() => expect(node.scrollTop).toBe(1200));
});

test("AI auto-scroll resumes after reopening while at the bottom", async () => {
  const { rerender, props } = await renderRunningAI();
  const node = document.querySelector<HTMLElement>(".ai-messages")!;
  Object.defineProperties(node, {
    scrollHeight: { configurable: true, value: 1200 },
    clientHeight: { configurable: true, value: 300 },
  });
  rerender(<AISidebar {...props} isOpen={false} />);
  node.scrollTop = 0;
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "while hidden" }));
  expect(node.scrollTop).toBe(0);
  rerender(<AISidebar {...props} isOpen={true} />);
  expect(node.scrollTop).toBe(1200);
});

const connectedTab: Tab = {
  id: "new-tab",
  session: {
    id: "hk-server", groupId: "", name: "hk", host: "example.test", port: 22,
    username: "root", authType: "password", privateKeyPath: "", credentialRef: "",
  },
  ref: { tabId: "new-tab", sessionId: "hk-server", generation: 8 },
  status: "connected",
  home: "/root", cwd: "/root", error: null,
};

const oldConversation = (host = "example.test"): AIConversation => ({
  id: "history-1", title: "历史 Docker 检查",
  providerId: "provider-1", modelId: "model-1", mode: "review",
  targetNames: ["hk (root@example.test)"],
  targetSessionIds: ["hk-server"],
  targetBindings: [{ sessionId: "hk-server", name: "hk", host, port: 22, username: "root" }],
  messages: [{ role: "user", content: "检查 Docker" }],
  updatedAt: "2026-11-03T07:00:00Z",
});

test("historical session uses the current connection after reconnect", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  await act(async () => {
    render(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned={true}
      isOpen={true} onTogglePin={vi.fn()} />);
  });
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  expect(screen.getByRole("button", { name: /会话：hk/ })).toBeTruthy();
  expect(screen.queryByText(/目标未连接/)).toBeNull();
});

test("changed host in historical conversation never silently rebinds", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation("other.test")]);
  await act(async () => {
    render(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned={true}
      isOpen={true} onTogglePin={vi.fn()} />);
  });
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  expect(screen.getByText(/服务器地址、账号已改变/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "忽略未匹配目标" }));
  expect(screen.queryByText(/服务器地址、账号已改变/)).toBeNull();
});

test("legacy conversation requires explicit target rebinding", async () => {
  const legacy = oldConversation();
  delete legacy.targetBindings;
  delete legacy.targetSessionIds;
  vi.mocked(api.AIConversations).mockResolvedValueOnce([legacy]);
  await act(async () => {
    render(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned={true}
      isOpen={true} onTogglePin={vi.fn()} />);
  });
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  expect(screen.getByText(/没有可验证的目标服务器信息/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "使用当前所选会话" }));
  expect(screen.queryByText(/没有可验证的目标服务器信息/)).toBeNull();
});

test("terminal AI uses the active terminal without an execution selector", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "cpa", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "gpt-test", name: "gpt-test" }],
  }]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    terminalScopeId="hk-server" pinned isOpen onTogglePin={vi.fn()} />));
  expect(screen.getByRole("complementary", { name: "终端 AI" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "AI 操作方式" })).toBeNull();
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), {
    target: { value: "检查当前目录" },
  });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledWith(expect.objectContaining({
    execution: "terminal", scopeId: "hk-server", targets: [connectedTab.ref],
  })));
});

test("terminal AI blocks sending during an alternate-screen program", async () => {
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    terminalScopeId="hk-server" terminalAlternate pinned isOpen onTogglePin={vi.fn()} />));
  expect(screen.getByText(/正在运行全屏交互程序/)).toBeTruthy();
});

test("global AI always uses independent execution", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  expect(screen.queryByRole("button", { name: "AI 操作方式" })).toBeNull();
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), {
    target: { value: "检查服务器" },
  });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledWith(expect.objectContaining({
    execution: "independent", scopeId: "", targets: [connectedTab.ref],
  })));
});

test("English controls have no obsolete execution selector", async () => {
  await initializeI18n("en");
  render(<AISidebar tabs={[]} pinned={false} isOpen={true} onTogglePin={vi.fn()} />);
  expect(screen.getByRole("complementary", { name: "AI Assistant" })).toBeTruthy();
  expect(screen.getByText("Let AI help manage your servers")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "AI execution method" })).toBeNull();
  expect(screen.getByPlaceholderText("Describe the task for AI...")).toBeTruthy();
});

test("execution mode is selected from the split send button, without sending", () => {
  render(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned isOpen
    onTogglePin={vi.fn()} />);
  expect(document.querySelector(".ai-controls")).toBeNull();
  expect(screen.queryByRole("combobox", { name: "执行模式" })).toBeNull();
  const trigger = screen.getByRole("button", { name: "执行模式：自动审查" });
  fireEvent.click(trigger);
  const automatic = screen.getByRole("menuitemradio", { name: "完全自动" });
  expect(automatic.getAttribute("aria-checked")).toBe("false");
  fireEvent.click(automatic);
  expect(screen.getByRole("button", { name: "执行模式：完全自动" })).toBeTruthy();
  expect(window.localStorage.getItem("openshell.ai.execution-mode.global")).toBe("auto");
  expect(api.AIStart).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "执行模式：完全自动" }));
  const menu = screen.getByRole("menu", { name: "执行模式" });
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "执行模式：完全自动" }));
});

test("global sessions are in the composer while terminal AI has no target toolbar", () => {
  const view = render(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned isOpen
    onTogglePin={vi.fn()} />);
  const global = screen.getByRole("complementary", { name: "AI 助手" });
  const selector = screen.getByRole("button", { name: /会话：hk/ });
  expect(selector.closest(".ai-compose")).toBeTruthy();
  expect(global.querySelector(".ai-compose-config--with-target")).toBeTruthy();
  expect(global.querySelector(".ai-controls")).toBeNull();
  view.rerender(<AISidebar tabs={[connectedTab]} active={connectedTab} pinned isOpen
    terminalScopeId="hk-server" onTogglePin={vi.fn()} />);
  expect(screen.queryByRole("button", { name: /会话：/ })).toBeNull();
  expect(document.querySelector(".ai-controls")).toBeNull();
  expect(screen.getByRole("complementary", { name: "终端 AI" }).querySelector(".ai-compose")).toBeTruthy();
  expect(screen.getByRole("button", { name: "执行模式：自动审查" })).toBeTruthy();
});

test("terminal history is filtered to the selected session", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([
    { ...oldConversation(), id: "global", scope: "global", title: "全局历史" },
    { ...oldConversation(), id: "terminal-hk", scope: "terminal", scopeId: "hk-server", title: "当前终端历史" },
    { ...oldConversation(), id: "terminal-us", scope: "terminal", scopeId: "us-server", title: "其他终端历史" },
  ]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    terminalScopeId="hk-server" pinned isOpen onTogglePin={vi.fn()} />));
  fireEvent.click(screen.getByRole("button", { name: "当前会话记录" }));
  expect(screen.getByText("当前终端历史")).toBeTruthy();
  expect(screen.queryByText("全局历史")).toBeNull();
  expect(screen.queryByText("其他终端历史")).toBeNull();
});

test("multi-session summary stays compact and selection retains exact targets", async () => {
  const extraTabs: Tab[] = [
    { ...connectedTab, id: "extra-1",
      session: { ...connectedTab.session, id: "region-1", name: "一台名称很长的服务器一号" },
      ref: { tabId: "extra-1", sessionId: "region-1", generation: 1 } },
    { ...connectedTab, id: "extra-2",
      session: { ...connectedTab.session, id: "region-2", name: "另一台名称很长的服务器二号" },
      ref: { tabId: "extra-2", sessionId: "region-2", generation: 1 } },
  ];
  render(<AISidebar tabs={[connectedTab, ...extraTabs]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />);
  expect(screen.queryByRole("button", { name: "收起 AI 栏" })).toBeNull();

  const selector = screen.getByRole("button", { name: /会话：hk/ });
  fireEvent.click(selector);
  const choices = screen.getAllByRole("checkbox");
  expect(choices).toHaveLength(3);
  expect((choices[0] as HTMLInputElement).disabled).toBe(false);
  expect(choices[0].closest("label")?.textContent).toBe("hk");
  expect(screen.getByRole("checkbox", { name: "hk" })).toBeTruthy();

  fireEvent.click(choices[1]);
  expect(selector.textContent).toContain("hk +1");
  expect(selector.getAttribute("title")).toContain("一台名称很长的服务器一号");
  expect(selector.getAttribute("aria-expanded")).toBe("true");

  fireEvent.click(choices[2]);
  expect(selector.textContent).toContain("hk +2");
  expect(selector.getAttribute("title")).toContain("另一台名称很长的服务器二号");
  expect(selector.getAttribute("aria-expanded")).toBe("true");

  fireEvent.click(choices[1]);
  expect(selector.textContent).toContain("hk +1");
  expect((choices[0] as HTMLInputElement).checked).toBe(true);
  expect((choices[1] as HTMLInputElement).checked).toBe(false);
  expect((choices[2] as HTMLInputElement).checked).toBe(true);

  fireEvent.click(choices[0]);
  expect((choices[0] as HTMLInputElement).checked).toBe(false);
  expect(selector.textContent).toContain("另一台名称很长的服务器二号");

  fireEvent.click(choices[2]);
  expect(selector.textContent).toContain("未选择会话");
});

test("new conversation stays a draft until its first message is submitted", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "provider-1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "model-1", name: "model" }],
  }]);
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));

  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  fireEvent.click(screen.getByRole("button", { name: "新对话" }));

  expect(api.AIStart).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  expect(document.querySelectorAll(".ai-history-entry")).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));

  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), {
    target: { value: "检查磁盘" },
  });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledWith(expect.objectContaining({
    conversationId: "", text: "检查磁盘",
  })));
});

test("new conversation shows zero context on the first click and retains history", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "provider-1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "model-1", name: "model", contextWindow: 262144 }],
  }]);
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  vi.mocked(api.AIContext).mockClear();
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));

  const meter = screen.getByRole("button", { name: "上下文使用情况" });
  expect(meter.textContent).toBe("0%");
  expect(api.AIContext).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  await waitFor(() => expect(meter.textContent).toBe("50%"));
  const historyRequests = vi.mocked(api.AIContext).mock.calls.length;

  fireEvent.click(screen.getByRole("button", { name: "新对话" }));
  expect(meter.textContent).toBe("0%");
  expect(api.AIContext).toHaveBeenCalledTimes(historyRequests);

  fireEvent.click(screen.getByRole("button", { name: "新对话" }));
  expect(meter.textContent).toBe("0%");
  expect(api.AIContext).toHaveBeenCalledTimes(historyRequests);

  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  await waitFor(() => expect(meter.textContent).toBe("50%"));
});

test("late context response cannot update a new conversation draft", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "provider-1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "model-1", name: "model", contextWindow: 262144 }],
  }]);
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  let resolveContext = (_stats: AIContextStats) => {};
  vi.mocked(api.AIContext).mockImplementationOnce(() => new Promise<AIContextStats>(resolve => {
    resolveContext = resolve;
  }));
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));

  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  await waitFor(() => expect(api.AIContext).toHaveBeenCalledWith("history-1", "provider-1", "model-1"));

  fireEvent.click(screen.getByRole("button", { name: "新对话" }));
  await act(async () => resolveContext({
    window: 262144, estimatedTokens: 131072, lastPromptTokens: 128000,
    compactionCount: 1, isEstimate: true,
  }));
  expect(screen.getByRole("button", { name: "上下文使用情况" }).textContent).toBe("0%");
});

test("context meter is local to the selected conversation and permits manual compaction", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "provider-1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "model-1", name: "model", contextWindow: 262144 }],
  }]);
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned={true} isOpen={true} onTogglePin={vi.fn()} />));
  fireEvent.click(screen.getByRole("button", { name: "全局对话记录" }));
  fireEvent.click(screen.getByRole("button", { name: /历史 Docker 检查/ }));
  await waitFor(() => expect(api.AIContext).toHaveBeenCalledWith("history-1", "provider-1", "model-1"));
  fireEvent.click(screen.getByRole("button", { name: "上下文使用情况" }));
  expect(screen.getByRole("dialog", { name: "上下文使用情况" }).textContent).toContain("131,072 / 262,144");
  fireEvent.click(screen.getByRole("button", { name: "压缩上下文" }));
  await waitFor(() => expect(api.AICompactConversation).toHaveBeenCalledWith("history-1"));
});


test("context meter is in header and dropdowns dismiss each other", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([oldConversation()]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    terminalScopeId="hk-server" pinned isOpen onTogglePin={vi.fn()} />));
  const panel = screen.getByRole("complementary", { name: "终端 AI" });
  expect(panel.querySelector(".ai-header .ai-context-control")).toBeTruthy();
  expect(panel.querySelector(".ai-compose .ai-context-control")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "上下文使用情况" }));
  expect(screen.getByRole("dialog", { name: "上下文使用情况" })).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "当前会话记录" }));
  expect(screen.queryByRole("dialog", { name: "上下文使用情况" })).toBeNull();
  expect(screen.getByRole("dialog", { name: "当前会话记录" })).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "上下文使用情况" }));
  expect(screen.queryByRole("dialog", { name: "当前会话记录" })).toBeNull();
});


test("global AI session selector stays closed when no SSH session exists", async () => {
  await act(async () => render(<AISidebar tabs={[]} pinned isOpen onTogglePin={vi.fn()} />));
  const trigger = screen.getByRole("button", { name: "会话：无已连接会话" });
  expect(trigger.getAttribute("title")).toBe("请先连接 SSH 会话");
  expect(trigger.getAttribute("aria-disabled")).toBe("true");
  fireEvent.click(trigger);
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(document.querySelector(".ai-target-menu")).toBeNull();
  expect(trigger.getAttribute("aria-expanded")).toBe("false");
});


test("AI composer recalls prior user prompts with arrows and restores unsent draft without UI changes", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([
    { ...oldConversation(), id: "older", scope: "global", messages: [{ role: "user", content: "检查旧日志" }] },
    { ...oldConversation(), id: "recent", scope: "global", updatedAt: "2026-11-20T00:00:00Z",
      messages: [
        { role: "user", content: "检查 CPU" },
        { role: "assistant", content: "CPU 正常" },
        { role: "user", content: "检查内存" },
      ] },
  ]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  const input = screen.getByPlaceholderText("描述需要 AI 执行的任务...") as HTMLTextAreaElement;
  const markup = input.closest(".ai-compose")?.innerHTML;
  fireEvent.change(input, { target: { value: "未发送的草稿" } });
  // A single-line draft recalls history even when its caret is at the end.
  input.setSelectionRange(input.value.length, input.value.length);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("检查内存");
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("检查 CPU");
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("检查旧日志");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(input.value).toBe("检查 CPU");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(input.value).toBe("检查内存");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(input.value).toBe("未发送的草稿");
  expect(input.closest(".ai-compose")?.querySelectorAll("textarea")).toHaveLength(1);
  expect(input.closest(".ai-compose")?.querySelectorAll("button").length).toBeGreaterThan(0);
  expect(markup).toContain("ai-compose-actions");
});

test("prompt history keeps multiline cursor navigation, selections and Chinese IME intact", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([{
    ...oldConversation(), scope: "global", messages: [{ role: "user", content: "历史输入" }],
  }]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  const input = screen.getByPlaceholderText("描述需要 AI 执行的任务...") as HTMLTextAreaElement;
  fireEvent.change(input, { target: { value: "第一行\n第二行" } });
  input.setSelectionRange(4, 4);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("第一行\n第二行");
  input.setSelectionRange(0, 0);
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("第一行\n第二行");
  fireEvent.compositionEnd(input);
  input.setSelectionRange(0, 2);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("第一行\n第二行");
  input.setSelectionRange(0, 0);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("历史输入");
  fireEvent.change(input, { target: { value: "编辑历史但不覆盖记录" } });
  input.setSelectionRange(0, 0);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("历史输入");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(input.value).toBe("编辑历史但不覆盖记录");
});

test("terminal AI arrow history only recalls that terminal session", async () => {
  vi.mocked(api.AIConversations).mockResolvedValueOnce([
    { ...oldConversation(), scope: "global", messages: [{ role: "user", content: "全局提示" }] },
    { ...oldConversation(), id: "hk", scope: "terminal", scopeId: "hk-server",
      messages: [{ role: "user", content: "当前终端提示" }] },
    { ...oldConversation(), id: "us", scope: "terminal", scopeId: "us-server",
      messages: [{ role: "user", content: "其他终端提示" }] },
  ]);
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    terminalScopeId="hk-server" pinned isOpen onTogglePin={vi.fn()} />));
  const input = screen.getByPlaceholderText("描述需要 AI 执行的任务...") as HTMLTextAreaElement;
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("当前终端提示");
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(input.value).toBe("当前终端提示");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(input.value).toBe("");
});

test("approval buttons prevent duplicate submissions and retain the request on error", async () => {
  await renderRunningAI();
  await waitFor(() => expect(screen.getByRole("button", { name: "停止任务" })).toBeTruthy());
  vi.mocked(api.AIApprove).mockClear();
  let rejectRequest!: (reason: Error) => void;
  vi.mocked(api.AIApprove).mockImplementationOnce(() => new Promise<void>((_, reject) => { rejectRequest = reject; }));
  act(() => events.get("ai:approval")?.({
    taskId: "task-1", approvalId: "approval-1", command: "docker restart demo",
    reason: "restart requested", policy: "dangerous", tabId: "tab-1",
  }));
  const approve = screen.getByRole("button", {name: "允许执行"}) as HTMLButtonElement;
  const deny = screen.getByRole("button", {name: "拒绝"}) as HTMLButtonElement;
  fireEvent.click(approve);
  expect(approve.disabled).toBe(true);
  expect(deny.disabled).toBe(true);
  fireEvent.click(deny);
  expect(api.AIApprove).toHaveBeenCalledTimes(1);
  await act(async () => rejectRequest(new Error("bridge unavailable")));
  expect(screen.getByText(/bridge unavailable/)).toBeTruthy();
  expect(screen.getByText("docker restart demo")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", {name: "拒绝"}));
  await waitFor(() => expect(screen.queryByText("docker restart demo")).toBeNull());
  expect(api.AIApprove).toHaveBeenLastCalledWith("approval-1", false);
});

test("buffers early reasoning, delta, and terminal state events arriving before AIStart resolves", async () => {
  vi.mocked(api.AIProviders).mockResolvedValue([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);

  let resolveStart!: (res: { taskId: string; conversationId: string }) => void;
  vi.mocked(api.AIStart).mockImplementationOnce(() => new Promise(resolve => { resolveStart = resolve; }));
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "检查环境" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledTimes(1));

  act(() => {
    events.get("ai:reasoning")?.({ taskId: "early-1", text: "analyzing host" });
    events.get("ai:delta")?.({ taskId: "early-1", text: "early output" });
  });
  await act(async () => resolveStart({ taskId: "early-1", conversationId: "conv-early-1" }));
  await waitFor(() => expect(screen.getByText("analyzing host")).toBeTruthy());
  expect(screen.getByText("early output")).toBeTruthy();
  expect(screen.getByRole("button", { name: "停止任务" })).toBeTruthy();
  act(() => events.get("ai:state")?.({ taskId: "early-1", status: "completed", detail: "" }));
  cleanup();

  let resolveFailStart!: (res: { taskId: string; conversationId: string }) => void;
  vi.mocked(api.AIStart).mockImplementationOnce(() => new Promise(resolve => { resolveFailStart = resolve; }));
  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "快速失败" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledTimes(2));

  act(() => {
    events.get("ai:state")?.({ taskId: "early-fail", status: "failed", detail: "upstream 502" });
  });
  await act(async () => resolveFailStart({ taskId: "early-fail", conversationId: "conv-early-2" }));
  await waitFor(() => expect(screen.getByText("upstream 502")).toBeTruthy());
  expect(screen.queryByRole("button", { name: "停止任务" })).toBeNull();
});

test("disables history and new buttons and avoids error class on Running while submitting", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  let resolveStart!: (res: { taskId: string; conversationId: string }) => void;
  vi.mocked(api.AIStart).mockImplementationOnce(() => new Promise(resolve => { resolveStart = resolve; }));

  await act(async () => render(<AISidebar tabs={[connectedTab]} active={connectedTab}
    pinned isOpen onTogglePin={vi.fn()} />));
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "检查负载" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));

  const historyBtn = screen.getByRole("button", { name: "全局对话记录" }) as HTMLButtonElement;
  const newBtn = screen.getByRole("button", { name: "新对话" }) as HTMLButtonElement;
  await waitFor(() => expect(historyBtn.disabled).toBe(true));
  expect(newBtn.disabled).toBe(true);
  const statusEl = document.querySelector(".ai-status");
  expect(statusEl?.textContent).toContain("正在执行");
  expect(statusEl?.classList.contains("ai-status--error")).toBe(false);

  await act(async () => resolveStart({ taskId: "task-busy", conversationId: "conv-busy" }));
  expect(historyBtn.disabled).toBe(true);
  expect(newBtn.disabled).toBe(true);

  act(() => events.get("ai:state")?.({ taskId: "task-busy", status: "completed", detail: "" }));
  await waitFor(() => expect(historyBtn.disabled).toBe(false));
  expect(newBtn.disabled).toBe(false);
});

test("global AI locks Turn 1 target when switching active terminal tabs", async () => {
  const tabB: Tab = {
    ...connectedTab,
    id: "tab-b",
    session: { ...connectedTab.session, id: "prod-b", name: "prod-b", host: "b.example.test" },
    ref: { tabId: "tab-b", sessionId: "prod-b", generation: 1 },
  };
  vi.mocked(api.AIProviders).mockResolvedValue([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  const props = { tabs: [connectedTab, tabB], pinned: true, isOpen: true, onTogglePin: vi.fn() };
  let view!: ReturnType<typeof render>;
  await act(async () => { view = render(<AISidebar {...props} active={connectedTab} />); });

  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "检查服务器 A" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenLastCalledWith(expect.objectContaining({
    targets: [connectedTab.ref],
  })));

  act(() => events.get("ai:state")?.({ taskId: "task-1", status: "completed", detail: "" }));
  view.rerender(<AISidebar {...props} active={tabB} />);

  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "继续检查同一台服务器" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenLastCalledWith(expect.objectContaining({
    conversationId: "conversation-1",
    targets: [connectedTab.ref],
  })));
});

test("renders live reasoning stream, clears on ai:conversation, and localizes empty cancelled state", async () => {
  await renderRunningAI();
  act(() => events.get("ai:reasoning")?.({ taskId: "task-1", text: "Thinking step 1" }));
  await waitFor(() => expect(screen.getByText("Thinking step 1")).toBeTruthy());
  expect(screen.getByText("思考中…")).toBeTruthy();

  act(() => events.get("ai:conversation")?.({
    ...oldConversation(),
    id: "conversation-1",
    scope: "global",
    messages: [{ role: "user", content: "检查日志" }, { role: "assistant", content: "已完成" }],
  }));
  await waitFor(() => expect(screen.queryByText("Thinking step 1")).toBeNull());

  act(() => events.get("ai:state")?.({ taskId: "task-1", status: "cancelled", detail: "" }));
  await waitFor(() => expect(screen.getByText("任务已取消")).toBeTruthy());
});

test("displays target, diff, and content preview on approval cards and notifies pending approval changes", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  const onPendingApprovalChange = vi.fn();
  await act(async () => {
    render(
      <AISidebar tabs={[connectedTab]} active={connectedTab} pinned isOpen
        onTogglePin={vi.fn()} onPendingApprovalChange={onPendingApprovalChange} />,
    );
  });
  fireEvent.change(screen.getByPlaceholderText("描述需要 AI 执行的任务..."), { target: { value: "修改配置" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(api.AIStart).toHaveBeenCalled());

  act(() => events.get("ai:approval")?.({
    taskId: "task-1",
    approvalId: "approval-1",
    policy: "write",
    targetName: "Prod Web (ops@10.0.0.10)",
    tool: "sftp_edit",
    command: "sftp_edit: /etc/nginx/nginx.conf",
    reason: "tune workers",
    tabId: connectedTab.id,
    diff: { old: "worker_processes 1;", new: "worker_processes auto;" },
  }));
  await waitFor(() => expect(screen.getByText("目标主机：Prod Web (ops@10.0.0.10)")).toBeTruthy());
  expect(screen.getByText("修改前")).toBeTruthy();
  expect(screen.getByText("修改后")).toBeTruthy();
  expect(screen.getByText("worker_processes 1;")).toBeTruthy();
  expect(screen.getByText("worker_processes auto;")).toBeTruthy();
  expect(onPendingApprovalChange).toHaveBeenLastCalledWith(true);

  act(() => events.get("ai:approval")?.({
    taskId: "task-1",
    approvalId: "approval-2",
    policy: "write",
    targetName: "Prod Web (ops@10.0.0.10)",
    tool: "sftp_write",
    command: "sftp_write: /tmp/app.env",
    reason: "write config",
    tabId: connectedTab.id,
    contentPreview: "PORT=8080\n",
  }));
  await waitFor(() => expect(screen.getByText("写入内容预览")).toBeTruthy());
  expect(screen.getByText("PORT=8080")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "允许执行" }));
  await waitFor(() => expect(api.AIApprove).toHaveBeenCalledWith("approval-2", true));
  await waitFor(() => expect(onPendingApprovalChange).toHaveBeenLastCalledWith(false));
});

test("retains partial streamed response when task is cancelled", async () => {
  await renderRunningAI();
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "Partial answer so far" }));
  act(() => events.get("ai:state")?.({ taskId: "task-1", status: "cancelled", detail: "" }));

  await waitFor(() => expect(screen.getByText("部分回复（任务已取消）")).toBeTruthy());
  expect(screen.getByText("Partial answer so far")).toBeTruthy();
  expect(screen.getByText("任务已取消")).toBeTruthy();
});

test("shows retry button on failed task and resubmits last prompt", async () => {
  vi.mocked(api.AIStart)
    .mockResolvedValueOnce({ taskId: "task-1", conversationId: "conversation-1" })
    .mockResolvedValueOnce({ taskId: "task-2", conversationId: "conversation-1" });
  await renderRunningAI();

  act(() => events.get("ai:state")?.({ taskId: "task-1", status: "failed", detail: "network timeout" }));
  const retryButton = await screen.findByRole("button", { name: "重试" });
  expect((retryButton as HTMLButtonElement).disabled).toBe(false);

  fireEvent.click(retryButton);
  await waitFor(() => expect(api.AIStart).toHaveBeenCalledTimes(2));
  expect(api.AIStart).toHaveBeenLastCalledWith(expect.objectContaining({ text: "检查日志" }));
});

test("splits inline streaming <think> blocks from Markdown answers", async () => {
  await renderRunningAI();
  act(() => {
    events.get("ai:delta")?.({
      taskId: "task-1",
      text: "<think>Checking disk usage</think>\n\n## Result\n\n```bash\ndf -h\n```",
    });
  });

  await waitFor(() => expect(screen.getByText("Checking disk usage")).toBeTruthy());
  expect(screen.getByText("思考过程")).toBeTruthy();
  expect(screen.getByRole("heading", { level: 2, name: "Result" })).toBeTruthy();
  expect(screen.getByText("df")).toBeTruthy();
});

test("shows jump-to-bottom button when scrolled up and ignores zero-height scroll resets", async () => {
  await renderRunningAI();
  const node = document.querySelector<HTMLElement>(".ai-messages")!;
  let clientHeight = 300;
  Object.defineProperties(node, {
    scrollHeight: { configurable: true, value: 1200 },
    clientHeight: { configurable: true, get: () => clientHeight },
  });

  node.scrollTop = 100;
  fireEvent.scroll(node);
  const jumpButton = await screen.findByRole("button", { name: "回到底部" });
  fireEvent.click(jumpButton);

  expect(node.scrollTop).toBe(1200);
  expect(screen.queryByRole("button", { name: "回到底部" })).toBeNull();

  // Zero-height collapse event must not disable follow-output or show jump button.
  clientHeight = 0;
  node.scrollTop = 0;
  fireEvent.scroll(node);
  expect(screen.queryByRole("button", { name: "回到底部" })).toBeNull();

  clientHeight = 300;
  act(() => events.get("ai:delta")?.({ taskId: "task-1", text: "more output" }));
  await waitFor(() => expect(node.scrollTop).toBe(1200));
});

test("closes open AIModelPicker dropdown when AISidebar becomes hidden", async () => {
  vi.mocked(api.AIProviders).mockResolvedValueOnce([{
    id: "p1", name: "provider", baseUrl: "https://example.test/v1", hasKey: true,
    models: [{ id: "test", name: "test" }],
  }]);
  const props = { tabs: [connectedTab], active: connectedTab, pinned: true, onTogglePin: vi.fn() };
  let view!: ReturnType<typeof render>;
  await act(async () => { view = render(<AISidebar {...props} isOpen />); });

  fireEvent.click(screen.getByRole("combobox", { name: "选择 AI 模型" }));
  expect(screen.getByRole("listbox")).toBeTruthy();

  view.rerender(<AISidebar {...props} isOpen={false} />);
  await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
});
