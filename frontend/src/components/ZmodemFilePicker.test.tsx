import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { initializeI18n } from "../i18n";
import { api } from "../bridge";
import type { Ref } from "../types";
import ZmodemFilePicker from "./ZmodemFilePicker";

const events = vi.hoisted(() => ({ callbacks: new Map<string, (payload: any) => void>() }));
vi.mock("../bridge", () => ({
  api: {
    NativeZmodemChooseUploadFiles: vi.fn(async () => ["C:\\Users\\test\\a.txt", "C:\\Users\\test\\b.txt"]),
    NativeZmodemChooseDownloadDir: vi.fn(async () => "C:\\Users\\test\\Downloads"),
    GetTransferDefaultLocalDir: vi.fn(async () => "C:\\Users\\test\\Downloads"),
    CheckNativeZmodemLocalDirectory: vi.fn(async () => {}),
    StartZmodemTransfer: vi.fn(async () => {}),
    CancelNativeZmodemSelection: vi.fn(async () => {}),
  },
  listen: (name: string, callback: (payload: any) => void) => {
    events.callbacks.set(name, callback);
    return () => events.callbacks.delete(name);
  },
  errorText: (error: unknown) => (error instanceof Error ? error.message : String(error)),
}));

const ref: Ref = { tabId: "tab-1", sessionId: "session-1", generation: 1 };
const emit = (name: string, payload: unknown) =>
  act(() => { events.callbacks.get(name)?.(payload); });

beforeEach(async () => {
  events.callbacks.clear();
  vi.clearAllMocks();
  await initializeI18n("zh-CN");
});
afterEach(cleanup);

test("renders no DOM modal dialog and starts multi-file upload via native OS file picker", async () => {
  const onClosed = vi.fn();
  const { container } = render(
    <ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} onClosed={onClosed} />,
  );
  expect(container.firstChild).toBeNull();

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 1,
    direction: "upload",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.NativeZmodemChooseUploadFiles).toHaveBeenCalledWith("session-1", "Prod"));
  await waitFor(() => expect(api.StartZmodemTransfer).toHaveBeenCalledWith(
    ref,
    1,
    "upload",
    ["C:\\Users\\test\\a.txt", "C:\\Users\\test\\b.txt"],
  ));
  expect(onClosed).toHaveBeenCalledWith(ref);
});

test("cancelling native file picker releases selection without starting transfer", async () => {
  vi.mocked(api.NativeZmodemChooseUploadFiles).mockResolvedValueOnce([]);
  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 2,
    direction: "upload",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.CancelNativeZmodemSelection).toHaveBeenCalledWith(ref, 2));
  expect(api.StartZmodemTransfer).not.toHaveBeenCalled();
});

test("download ask mode prompts native OS folder picker and starts directory receive", async () => {
  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 3,
    direction: "download",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.NativeZmodemChooseDownloadDir).toHaveBeenCalledWith("session-1", "Prod"));
  await waitFor(() => expect(api.StartZmodemTransfer).toHaveBeenCalledWith(
    ref,
    3,
    "download",
    ["C:\\Users\\test\\Downloads"],
  ));
});

test("cancelling native folder picker releases download selection", async () => {
  vi.mocked(api.NativeZmodemChooseDownloadDir).mockResolvedValueOnce("");
  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 4,
    direction: "download",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.CancelNativeZmodemSelection).toHaveBeenCalledWith(ref, 4));
  expect(api.StartZmodemTransfer).not.toHaveBeenCalled();
});

test("download auto mode uses writable default directory without opening native dialog", async () => {
  render(<ZmodemFilePicker activeRef={ref} downloadMode="auto" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 5,
    direction: "download",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.StartZmodemTransfer).toHaveBeenCalledWith(
    ref,
    5,
    "download",
    ["C:\\Users\\test\\Downloads"],
  ));
  expect(api.CheckNativeZmodemLocalDirectory).toHaveBeenCalledWith("C:\\Users\\test\\Downloads");
  expect(api.NativeZmodemChooseDownloadDir).not.toHaveBeenCalled();
});

test("download auto mode falls back to native folder picker if default folder is unwritable", async () => {
  vi.mocked(api.CheckNativeZmodemLocalDirectory).mockRejectedValueOnce(new Error("read-only"));
  vi.mocked(api.NativeZmodemChooseDownloadDir).mockResolvedValueOnce("D:\\Fallback");
  render(<ZmodemFilePicker activeRef={ref} downloadMode="auto" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 6,
    direction: "download",
    sessionName: "Prod",
    passive: true,
  });

  await waitFor(() => expect(api.NativeZmodemChooseDownloadDir).toHaveBeenCalledWith("session-1", "Prod"));
  await waitFor(() => expect(api.StartZmodemTransfer).toHaveBeenCalledWith(
    ref,
    6,
    "download",
    ["D:\\Fallback"],
  ));
});

test("queuedPaths upload starts immediately without opening native OS file dialog", async () => {
  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", {
    ref,
    selectionId: 7,
    direction: "upload",
    sessionName: "Prod",
    queuedPaths: ["D:\\drop\\1.bin", "D:\\drop\\2.bin"],
    passive: true,
  });

  await waitFor(() => expect(api.StartZmodemTransfer).toHaveBeenCalledWith(
    ref,
    7,
    "upload",
    ["D:\\drop\\1.bin", "D:\\drop\\2.bin"],
  ));
  expect(api.NativeZmodemChooseUploadFiles).not.toHaveBeenCalled();
});

test("serializes concurrent dialogs and drops cancelled queued items before prompt", async () => {
  let resolveFirst!: (paths: string[]) => void;
  vi.mocked(api.NativeZmodemChooseUploadFiles).mockImplementationOnce(
    () => new Promise<string[]>(resolve => { resolveFirst = resolve; }),
  );
  const ref2: Ref = { tabId: "tab-2", sessionId: "session-2", generation: 1 };
  const ref3: Ref = { tabId: "tab-3", sessionId: "session-3", generation: 1 };

  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={vi.fn()} />);

  emit("ssh:native-zmodem-auto-intent", { ref, selectionId: 10, direction: "upload", sessionName: "One" });
  emit("ssh:native-zmodem-auto-intent", { ref: ref2, selectionId: 11, direction: "download", sessionName: "Two" });
  emit("ssh:native-zmodem-auto-intent", { ref: ref3, selectionId: 12, direction: "download", sessionName: "Three" });

  await waitFor(() => expect(api.NativeZmodemChooseUploadFiles).toHaveBeenCalledTimes(1));
  expect(api.NativeZmodemChooseDownloadDir).not.toHaveBeenCalled();

  // Cancel item 11 while item 10 dialog is open.
  emit("ssh:native-zmodem-selection", { ref: ref2, selectionId: 11, active: false });

  await act(async () => {
    resolveFirst(["C:\\one.txt"]);
  });

  await waitFor(() => expect(api.NativeZmodemChooseDownloadDir).toHaveBeenCalledTimes(1));
  expect(api.NativeZmodemChooseDownloadDir).toHaveBeenCalledWith("session-3", "Three");
});

test("releases selection on StartZmodemTransfer error while suppressing clean context cancellation", async () => {
  const onNotice = vi.fn();
  vi.mocked(api.StartZmodemTransfer).mockRejectedValueOnce(new Error("SSH terminal busy"));
  render(<ZmodemFilePicker activeRef={ref} downloadMode="ask" onNotice={onNotice} />);

  emit("ssh:native-zmodem-auto-intent", { ref, selectionId: 20, direction: "upload", sessionName: "Prod" });
  await waitFor(() => expect(api.CancelNativeZmodemSelection).toHaveBeenCalledWith(ref, 20));
  expect(onNotice).toHaveBeenCalledTimes(1);

  onNotice.mockClear();
  vi.mocked(api.StartZmodemTransfer).mockRejectedValueOnce(new Error("context canceled"));
  emit("ssh:native-zmodem-auto-intent", { ref, selectionId: 21, direction: "upload", sessionName: "Prod" });
  await waitFor(() => expect(api.CancelNativeZmodemSelection).toHaveBeenCalledWith(ref, 21));
  expect(onNotice).not.toHaveBeenCalled();

  emit("ssh:native-zmodem-command-error", { ref, error: "busy" });
  emit("ssh:native-zmodem-unsupported", { ref, error: "overflow" });
  expect(onNotice).toHaveBeenCalledTimes(2);
});
