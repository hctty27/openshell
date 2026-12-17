import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { initializeI18n } from "../i18n";
import type { NativeZmodemBatch } from "../features/transfers/useNativeZmodemTransfers";
import type { Ref } from "../types";
import ZmodemTransferOverlay from "./ZmodemTransferOverlay";

vi.mock("../bridge", () => ({
  errorText: (error: unknown) => (error instanceof Error ? error.message : String(error)),
}));

const ref: Ref = { tabId: "tab-1", sessionId: "session-1", generation: 1 };

beforeEach(async () => {
  await initializeI18n("zh-CN");
});
afterEach(cleanup);

function makeBatch(overrides: Partial<NativeZmodemBatch> = {}): NativeZmodemBatch {
  return {
    id: "batch-1",
    ref,
    direction: "download",
    status: "running",
    files: [
      { name: "archive(1).tar.gz", total: 1000, bytes: 500, status: "running" },
      { name: "notes.txt", total: 200, bytes: 0, status: "queued" },
    ],
    activeFileIndex: 0,
    bytes: 500,
    total: 1200,
    speed: "250 B/s",
    etaSeconds: 3,
    localDir: "C:\\Downloads",
    ...overrides,
  };
}

test("renders floating transfer progress, multi-file list, speed, ETA, cancel and auto-close checkbox", () => {
  const onCancel = vi.fn();
  const onAutoCloseChange = vi.fn();
  const onDismiss = vi.fn();

  render(
    <ZmodemTransferOverlay
      batch={makeBatch()}
      dismissed={false}
      autoClose={false}
      onAutoCloseChange={onAutoCloseChange}
      onCancel={onCancel}
      onDismiss={onDismiss}
      onOpenLocalPath={vi.fn()}
    />,
  );

  expect(screen.getByRole("region", { name: "ZMODEM 接收" })).toBeTruthy();
  expect(screen.getByText("1 / 2")).toBeTruthy();
  expect(screen.getAllByText("archive(1).tar.gz").length).toBeGreaterThanOrEqual(1);
  expect(screen.getByText("notes.txt")).toBeTruthy();
  expect(screen.getByText(/250 B\/s/)).toBeTruthy();
  expect(screen.getByText(/预计剩余 3 秒/)).toBeTruthy();
  expect(screen.getByRole("progressbar").getAttribute("aria-valuenow")).toBe("42");

  fireEvent.click(screen.getByRole("checkbox"));
  expect(onAutoCloseChange).toHaveBeenCalledWith(true);

  fireEvent.click(screen.getByRole("button", { name: "取消传输" }));
  expect(onCancel).toHaveBeenCalledOnce();

  fireEvent.click(screen.getByRole("button", { name: "隐藏进度窗口" }));
  expect(onDismiss).toHaveBeenCalledOnce();
});

test("shows Open folder action on completed download pointing to lastSavedPath", () => {
  const onOpenLocalPath = vi.fn();
  const onDismiss = vi.fn();
  render(
    <ZmodemTransferOverlay
      batch={makeBatch({
        status: "completed",
        bytes: 1200,
        lastSavedPath: "C:\\Downloads\\archive(1).tar.gz",
        files: [
          { name: "archive(1).tar.gz", total: 1000, bytes: 1000, status: "completed", savedPath: "C:\\Downloads\\archive(1).tar.gz" },
          { name: "notes.txt", total: 200, bytes: 0, status: "skipped" },
        ],
      })}
      dismissed={false}
      autoClose={false}
      onAutoCloseChange={vi.fn()}
      onCancel={vi.fn()}
      onDismiss={onDismiss}
      onOpenLocalPath={onOpenLocalPath}
    />,
  );

  expect(screen.getByText("已跳过")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "打开文件夹" }));
  expect(onOpenLocalPath).toHaveBeenCalledWith("C:\\Downloads\\archive(1).tar.gz");
});

test("hides completely when dismissed or without active batch", () => {
  const { container, rerender } = render(
    <ZmodemTransferOverlay
      batch={makeBatch()}
      dismissed={true}
      autoClose={false}
      onAutoCloseChange={vi.fn()}
      onCancel={vi.fn()}
      onDismiss={vi.fn()}
      onOpenLocalPath={vi.fn()}
    />,
  );
  expect(container.firstChild).toBeNull();

  rerender(
    <ZmodemTransferOverlay
      batch={undefined}
      dismissed={false}
      autoClose={false}
      onAutoCloseChange={vi.fn()}
      onCancel={vi.fn()}
      onDismiss={vi.fn()}
      onOpenLocalPath={vi.fn()}
    />,
  );
  expect(container.firstChild).toBeNull();
});
