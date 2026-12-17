import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { initializeI18n } from "../i18n";
import AIMarkdown from "./AIMarkdown";
import { splitThinkContent } from "../features/ai/thinkContent";

beforeEach(async () => {
  await initializeI18n("zh-CN");
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

test("renders headings, lists, pipe tables, inline code, and preserves snake_case identifiers", () => {
  const md = [
    "# Server Status",
    "",
    "Check `worker_processes` and sftp_read_range with **bold** and _italic_.",
    "",
    "- first item",
    "- second item",
    "",
    "| Service | State |",
    "| --- | --- |",
    "| nginx | active |",
  ].join("\n");

  const { container } = render(<AIMarkdown content={md} />);
  expect(container.querySelector("h1")?.textContent).toBe("Server Status");
  expect(container.querySelector("strong")?.textContent).toBe("bold");
  expect(container.querySelector("em")?.textContent).toBe("italic");
  expect(container.querySelector("code")?.textContent).toBe("worker_processes");
  expect(container.textContent).toContain("sftp_read_range");
  expect(container.querySelectorAll("li")).toHaveLength(2);
  expect(container.querySelector("table")?.textContent).toContain("nginx");
});

test("blocks unsafe link schemes and does not execute raw script tags", () => {
  const md = [
    "Unsafe [click](javascript:alert(1)) and safe [docs](https://example.test/docs).",
    "",
    "<script>alert(1)</script>",
  ].join("\n");

  const { container } = render(<AIMarkdown content={md} />);
  const links = Array.from(container.querySelectorAll("a"));
  expect(links).toHaveLength(1);
  expect(links[0].getAttribute("href")).toBe("https://example.test/docs");
  expect(links[0].getAttribute("rel")).toBe("noopener noreferrer");
  expect(container.querySelector("script")).toBeNull();
  expect(container.textContent).toContain("<script>alert(1)</script>");
});

test("highlights code blocks, copies to clipboard, and gates terminal Run button", () => {
  const writeText = vi.fn(async () => {});
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText },
  });
  const onRunCommand = vi.fn();

  const md = [
    "```bash",
    "systemctl status nginx --no-pager",
    "```",
    "",
    "```console",
    "$ docker ps -a",
    "```",
    "",
    "```json",
    '{"ok": true, "count": 3}',
    "```",
  ].join("\n");

  const { container, rerender } = render(<AIMarkdown content={md} onRunCommand={onRunCommand} />);
  expect(container.querySelector(".ai-tok-keyword")?.textContent).toBe("systemctl");
  expect(container.querySelector(".ai-tok-flag")?.textContent).toBe("--no-pager");
  expect(container.querySelector(".ai-tok-key")?.textContent).toBe('"ok"');
  expect(container.querySelector(".ai-tok-number")?.textContent).toBe("3");

  const copyButtons = screen.getAllByRole("button", { name: "复制" });
  fireEvent.click(copyButtons[0]);
  expect(writeText).toHaveBeenCalledWith("systemctl status nginx --no-pager");
  expect(screen.getByRole("button", { name: "已复制" })).toBeTruthy();

  const runButtons = screen.getAllByRole("button", { name: "运行" });
  expect(runButtons).toHaveLength(2);
  fireEvent.click(runButtons[0]);
  expect(onRunCommand).toHaveBeenNthCalledWith(1, "systemctl status nginx --no-pager");
  fireEvent.click(runButtons[1]);
  expect(onRunCommand).toHaveBeenNthCalledWith(2, "docker ps -a");

  rerender(<AIMarkdown content={md} streaming onRunCommand={onRunCommand} />);
  expect(screen.queryByRole("button", { name: "运行" })).toBeNull();
});

test("splitThinkContent handles closed, streaming unclosed, code-escaped, and API reasoning", () => {
  expect(splitThinkContent("<think>step 1</think>\n\nFinal answer")).toEqual({
    thinking: "step 1",
    answer: "Final answer",
    thinkingInProgress: false,
  });

  expect(splitThinkContent("<think>streaming thought...")).toEqual({
    thinking: "streaming thought...",
    answer: "",
    thinkingInProgress: true,
  });

  const withCode = "Example:\n```xml\n<think>keep inside code</think>\n```\nAnd inline `<think>inline</think>`.";
  expect(splitThinkContent(withCode)).toEqual({
    thinking: "",
    answer: withCode,
    thinkingInProgress: false,
  });

  expect(splitThinkContent("<think>inline thought</think>\nAnswer", "api reasoning")).toEqual({
    thinking: "api reasoning\n\ninline thought",
    answer: "Answer",
    thinkingInProgress: false,
  });
});
