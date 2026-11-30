import { beforeEach as beforeLanguageTest } from "vitest";
import { initializeI18n as setTestLanguage } from "../i18n";
beforeLanguageTest(() => setTestLanguage("zh-CN"));
import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
  within,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { DialogProvider, useDialogs } from "./DialogProvider";

function TestButtons({
  onConfirm,
  onInput,
  onChoice = () => {},
}: {
  onConfirm: (accepted: boolean) => void;
  onInput: (value: string | null) => void;
  onChoice?: (value: string | null) => void;
}) {
  const dialogs = useDialogs();
  return (
    <>
      <button
        onClick={async () =>
          onConfirm(
            await dialogs.confirm({
              title: "删除会话",
              description: "该操作无法撤销",
              tone: "danger",
              confirmLabel: "删除",
            }),
          )
        }
      >
        打开确认
      </button>
      <button
        onClick={async () =>
          onInput(
            await dialogs.input({
              title: "新建分组",
              label: "分组名称",
              placeholder: "例如：生产服务器",
              confirmLabel: "创建分组",
            }),
          )
        }
      >
        打开输入
      </button>
      <button
        onClick={async () =>
          onChoice(
            await dialogs.choose({
              title: "发现文件冲突",
              description: "目标位置已存在「server_naming.js」（1/1）。",
              tone: "warning",
              cancelLabel: "取消本次传输",
              choices: [
                { value: "overwrite", label: "覆盖当前", description: "只替换当前文件。", icon: "file-check" },
                { value: "overwrite-all", label: "全部覆盖", description: "后续同名文件全部覆盖。", icon: "files", tone: "warning" },
                { value: "skip", label: "跳过当前", description: "保留当前目标文件。", icon: "file-minus" },
                { value: "skip-all", label: "全部跳过", description: "后续同名文件全部跳过。", icon: "list-x" },
              ],
            }),
          )
        }
      >
        打开选择
      </button>
    </>
  );
}
afterEach(cleanup);

test("themed input trims text and resolves without browser prompt", async () => {
  const onConfirm = vi.fn();
  const onInput = vi.fn();
  render(
    <DialogProvider>
      <TestButtons onConfirm={onConfirm} onInput={onInput} />
    </DialogProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "打开输入" }));
  expect(await screen.findByRole("dialog", { name: "新建分组" })).toBeTruthy();
  const input = screen.getByRole("textbox", { name: "分组名称" });
  fireEvent.change(input, { target: { value: "  生产服务器  " } });
  fireEvent.click(screen.getByRole("button", { name: "创建分组" }));
  await waitFor(() => expect(onInput).toHaveBeenCalledWith("生产服务器"));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("danger confirmation does not execute on cancel and resolves on accept", async () => {
  const onConfirm = vi.fn();
  const onInput = vi.fn();
  render(
    <DialogProvider>
      <TestButtons onConfirm={onConfirm} onInput={onInput} />
    </DialogProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "打开确认" }));
  expect(
    await screen.findByRole("alertdialog", { name: "删除会话" }),
  ).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  await waitFor(() => expect(onConfirm).toHaveBeenCalledWith(false));
  fireEvent.click(screen.getByRole("button", { name: "打开确认" }));
  fireEvent.click(screen.getByRole("button", { name: "删除" }));
  await waitFor(() => expect(onConfirm).toHaveBeenCalledWith(true));
});


test("choice dialog uses descriptive vertical actions and keeps cancel separate", async () => {
  const onChoice = vi.fn();
  render(
    <DialogProvider>
      <TestButtons onConfirm={vi.fn()} onInput={vi.fn()} onChoice={onChoice} />
    </DialogProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "打开选择" }));
  const dialog = await screen.findByRole("dialog", { name: "发现文件冲突" });
  const choices = within(dialog).getByRole("group", { name: "发现文件冲突" });
  expect(choices.querySelectorAll("button")).toHaveLength(4);
  expect(within(choices).getByRole("button", { name: /覆盖当前.*只替换当前文件/ })).toBeTruthy();
  const overwriteAll = within(choices).getByRole("button", { name: /全部覆盖/ });
  expect(overwriteAll.classList.contains("app-dialog__choice--warning")).toBe(true);
  expect(overwriteAll.classList.contains("app-dialog__choice--primary")).toBe(false);
  expect(within(dialog).getByRole("button", { name: "取消本次传输" }).closest(".app-dialog__actions--choice-footer")).toBeTruthy();

  fireEvent.click(within(choices).getByRole("button", { name: /全部跳过/ }));
  await waitFor(() => expect(onChoice).toHaveBeenCalledWith("skip-all"));
});
