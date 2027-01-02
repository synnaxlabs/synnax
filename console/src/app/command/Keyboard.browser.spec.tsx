// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";
import { createConsoleWrapper, type TestStore, textLeftOf } from "@/testutil";

const renderKeyboard = async (
  shortcut: Partial<Session.Shortcut.SliceState> = {},
): Promise<TestStore> => {
  const { wrapper: Console, store } = await createConsoleWrapper({
    client: null,
    preloadedState: {
      [Session.Shortcut.SLICE_NAME]: {
        ...Session.Shortcut.ZERO_SLICE_STATE,
        ...shortcut,
      },
    },
  });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      {children}
      <Modals.Stack />
    </Console>
  );
  render(<Command.Keyboard />, { wrapper });
  return store;
};

const keysOf = (store: TestStore): Record<string, string[]> =>
  store.getState()[Session.Shortcut.SLICE_NAME].keys;

const record = (name: string): void => {
  fireEvent.click(screen.getByRole("button", { name: `Change the keys of ${name}` }));
};

// The wrapper names Linux as the OS, so Mod is Ctrl.
const press = (init: KeyboardEventInit): void => {
  act(() => {
    fireEvent.keyDown(document.body, init);
  });
};

const keyOf = (name: string): string => {
  const command = Command.COMMANDS.find(({ commandName }) => commandName === name);
  if (command == null) throw new Error(`no command ${name}`);
  return command.key;
};

// Shift and 1 on a US keyboard, which types "!".
const SHIFT_1: KeyboardEventInit = { key: "!", code: "Digit1", shiftKey: true };

describe("Command.Keyboard", () => {
  it("should list each command with its keys", async () => {
    await renderKeyboard();
    const undo = screen.getByRole("button", { name: "Change the keys of Undo" });
    expect(within(undo).getByText("Ctrl")).toBeTruthy();
    expect(within(undo).getByText("Z")).toBeTruthy();
  });

  it("should line up the commands with the title of their group", async () => {
    await renderKeyboard();
    const [heading] = screen.getAllByRole("button", { expanded: true });
    expect(
      Math.abs(textLeftOf(heading) - textLeftOf(screen.getByText("Undo"))),
    ).toBeLessThan(1);
  });

  it("should give a command the keys a person presses", async () => {
    const store = await renderKeyboard();
    record("Undo");
    expect(screen.getByText("Press keys")).toBeTruthy();
    press({ key: "u", code: "KeyU", ctrlKey: true, altKey: true });
    expect(keysOf(store)).toEqual({
      [Shortcut.UNDO_COMMAND]: [Shortcut.format(Shortcut.parse("Mod+Alt+U"))],
    });
    expect(screen.queryByText("Press keys")).toBeNull();
  });

  it("should run no command for the keys a person records", async () => {
    await renderKeyboard();
    let ran = false;
    const listener = (): void => {
      ran = true;
    };
    document.addEventListener("keydown", listener);
    record("Undo");
    press({ key: "u", code: "KeyU", ctrlKey: true });
    document.removeEventListener("keydown", listener);
    expect(ran).toBe(false);
  });

  it("should end the recording with no change on Escape", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "Escape", code: "Escape" });
    expect(keysOf(store)).toEqual({});
    expect(screen.queryByText("Press keys")).toBeNull();
  });

  it("should refuse F1 to F12, alone or with Shift", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "F5", code: "F5" });
    press({ key: "F5", code: "F5", shiftKey: true });
    expect(keysOf(store)).toEqual({});
    expect(screen.getByText(/F1 to F12 are kept for control keys/)).toBeTruthy();
    press({ key: "F5", code: "F5", ctrlKey: true });
    expect(keysOf(store)).toEqual({
      [Shortcut.UNDO_COMMAND]: [Shortcut.format(Shortcut.parse("Mod+F5"))],
    });
  });

  it("should take F2 alone, which control keys never use", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "F2", code: "F2" });
    expect(screen.queryByText(/F1 to F12 are kept for control keys/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Replace" }));
    expect(keysOf(store)[Shortcut.UNDO_COMMAND]).toEqual([
      Shortcut.format(Shortcut.parse("F2")),
    ]);
  });

  it("should ask before it takes a key that another command uses", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true });
    expect(keysOf(store)).toEqual({});
    expect(screen.getByText(/runs Redo/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Replace" }));
    expect(keysOf(store)).toEqual({
      [Shortcut.UNDO_COMMAND]: [Shortcut.format(Shortcut.parse("Mod+Shift+Z"))],
      [Shortcut.REDO_COMMAND]: [],
    });
  });

  it("should ask before it takes a key that Shift turns into a symbol", async () => {
    const store = await renderKeyboard();
    record("Align left");
    press(SHIFT_1);
    expect(keysOf(store)).toEqual({});
    expect(screen.getByText(/runs Zoom to fit/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Replace" }));
    expect(keysOf(store)).toEqual({
      [keyOf("Align left")]: ["Shift+1"],
      [keyOf("Zoom to fit")]: [],
    });
  });

  it("should ask before it takes a default key that has Shift and a symbol", async () => {
    await renderKeyboard();
    record("Align left");
    press({ key: "_", code: "Minus", ctrlKey: true, shiftKey: true });
    expect(screen.getByText(/runs Zoom out/)).toBeTruthy();
  });

  it("should ask before an area command takes a key the window runs", async () => {
    await renderKeyboard();
    record("Align left");
    press({ key: "/", code: "Slash", ctrlKey: true });
    expect(screen.getByText(/runs Show keyboard shortcuts/)).toBeTruthy();
  });

  it("should ask before an area command takes the key that toggles a toolbar", async () => {
    const store = await renderKeyboard();
    record("Pause or resume live plotting");
    press({ key: "r", code: "KeyR", altKey: true });
    expect(keysOf(store)).toEqual({});
    expect(screen.getByText(/runs Toggle ranges toolbar/)).toBeTruthy();
  });

  it("should take a key of another area with no question", async () => {
    const store = await renderKeyboard();
    record("Rename");
    press({ key: "h", code: "KeyH" });
    expect(keysOf(store)).toEqual({ [keyOf("Rename")]: ["H"] });
  });

  it.each<{ command: string; init: KeyboardEventInit }>([
    {
      command: "Format code",
      init: { key: "F", code: "KeyF", shiftKey: true, altKey: true },
    },
    { command: "Filter files", init: { key: "f", code: "KeyF", ctrlKey: true } },
    { command: "Zoom in", init: { key: "=", code: "Equal", ctrlKey: true } },
    { command: "Group selection", init: { key: "g", code: "KeyG", ctrlKey: true } },
  ])(
    "should ask before Close dialog takes the key of $command, which runs in a dialog",
    async ({ command, init }) => {
      const store = await renderKeyboard();
      record("Close dialog");
      press(init);
      expect(keysOf(store)).toEqual({});
      expect(screen.getByText(new RegExp(`runs .*${command}`))).toBeTruthy();
    },
  );

  it.each<{ command: string; init: KeyboardEventInit }>([
    { command: "Show all actions", init: { key: "k", code: "KeyK", ctrlKey: true } },
    {
      command: "Run the third action",
      init: { key: "Enter", code: "Enter", altKey: true },
    },
  ])(
    "should ask before Rename takes the key of $command in the search palette",
    async ({ command, init }) => {
      const store = await renderKeyboard();
      record("Rename");
      press(init);
      expect(keysOf(store)).toEqual({});
      expect(screen.getByText(new RegExp(`runs .*${command}`))).toBeTruthy();
    },
  );

  it("should give Close dialog a key of a page with no question", async () => {
    const store = await renderKeyboard();
    record("Close dialog");
    press({ key: "h", code: "KeyH" });
    expect(keysOf(store)).toEqual({ [keyOf("Close dialog")]: ["H"] });
  });

  it("should replace the keys another command has when a person clicks Replace", async () => {
    const zoomOut = keyOf("Zoom out");
    const store = await renderKeyboard({ keys: { [zoomOut]: ["Mod+-"] } });
    record("Align left");
    press({ key: "-", code: "Minus", ctrlKey: true });
    expect(screen.getByText(/runs Zoom out/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Reset the keys of Zoom out" }));
    fireEvent.click(screen.getByRole("button", { name: "Replace" }));
    expect(keysOf(store)).toEqual({
      [keyOf("Align left")]: ["Mod+-"],
      [zoomOut]: ["Mod+Shift+-"],
    });
  });

  it("should keep keys a command took while a conflict was open", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true });
    expect(screen.getByText(/runs Redo/)).toBeTruthy();
    record("Redo");
    press({ key: "y", code: "KeyY", ctrlKey: true });
    expect(screen.queryByText(/runs Redo/)).toBeNull();
    expect(keysOf(store)).toEqual({ [Shortcut.REDO_COMMAND]: ["Mod+Y"] });
  });

  it("should leave both commands as they were when a person cancels a conflict", async () => {
    const store = await renderKeyboard();
    record("Undo");
    press({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(keysOf(store)).toEqual({});
    expect(screen.queryByText(/runs Redo/)).toBeNull();
  });

  it("should store no change when a person records a default key that has a symbol", async () => {
    const store = await renderKeyboard({
      keys: { [keyOf("Zoom to fit")]: [] },
    });
    record("Zoom to fit");
    press(SHIFT_1);
    expect(keysOf(store)).toEqual({});
  });

  it("should store no change when a person records the default keys", async () => {
    const store = await renderKeyboard({
      keys: { [Shortcut.UNDO_COMMAND]: ["Mod+Alt+U"] },
    });
    record("Undo");
    press({ key: "z", code: "KeyZ", ctrlKey: true });
    expect(keysOf(store)).toEqual({});
  });

  it("should remove the keys of a command", async () => {
    const store = await renderKeyboard();
    record("Undo");
    fireEvent.click(screen.getByRole("button", { name: "Remove keys" }));
    expect(keysOf(store)).toEqual({ [Shortcut.UNDO_COMMAND]: [] });
    expect(
      within(screen.getByRole("button", { name: "Change the keys of Undo" })).getByText(
        "Add keys",
      ),
    ).toBeTruthy();
  });

  it("should reset one command to its default keys", async () => {
    const store = await renderKeyboard({
      keys: { [Shortcut.UNDO_COMMAND]: ["Mod+Alt+U"], [Shortcut.REDO_COMMAND]: [] },
    });
    fireEvent.click(screen.getByRole("button", { name: "Reset the keys of Undo" }));
    expect(keysOf(store)).toEqual({ [Shortcut.REDO_COMMAND]: [] });
  });

  it("should reset every command after a person confirms", async () => {
    const store = await renderKeyboard({
      keys: { [Shortcut.UNDO_COMMAND]: ["Mod+Alt+U"] },
    });
    fireEvent.click(screen.getByRole("button", { name: "Reset all" }));
    expect(await screen.findByText("Reset every keyboard shortcut?")).toBeTruthy();
    const buttons = screen.getAllByRole("button", { name: "Reset all" });
    await act(async () => {
      fireEvent.click(buttons[buttons.length - 1]);
    });
    expect(keysOf(store)).toEqual({});
  });

  it("should turn off single-key shortcuts with the switch", async () => {
    const store = await renderKeyboard();
    fireEvent.click(screen.getByRole("checkbox", { name: "Single-key shortcuts" }));
    expect(store.getState()[Session.Shortcut.SLICE_NAME].singleKeysDisabled).toBe(true);
  });

  it("should find a command by any chord of the pressed keys", async () => {
    await renderKeyboard();
    fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
    act(() => {
      fireEvent.keyDown(screen.getByPlaceholderText("Press keys"), SHIFT_1);
    });
    expect(
      screen.getByRole("button", { name: "Change the keys of Zoom to fit" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Change the keys of Undo" }),
    ).toBeNull();
  });

  it("should forget the pressed keys when Escape ends a search by keys", async () => {
    await renderKeyboard();
    fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
    act(() => {
      fireEvent.keyDown(screen.getByPlaceholderText("Press keys"), SHIFT_1);
    });
    act(() => {
      fireEvent.keyDown(screen.getByRole("textbox"), {
        key: "Escape",
        code: "Escape",
      });
    });
    fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
    expect(screen.getByPlaceholderText("Press keys")).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Change the keys of Undo" }),
    ).toBeTruthy();
  });

  it("should find a command by name", async () => {
    await renderKeyboard();
    fireEvent.change(screen.getByPlaceholderText("Search shortcuts"), {
      target: { value: "redo" },
    });
    expect(
      screen.getByRole("button", { name: "Change the keys of Redo" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Change the keys of Undo" }),
    ).toBeNull();
  });

  it.each([
    ["cut", "Cut", "Show keyboard shortcuts"],
    ["bradley", "Connect Allen-Bradley controller", "Cut"],
    ["mirror", "Flip horizontal", "Cut"],
    ["mirror horizontal", "Flip horizontal", "Flip vertical"],
  ])("should find a command by %s", async (term, found, other) => {
    await renderKeyboard();
    fireEvent.change(screen.getByPlaceholderText("Search shortcuts"), {
      target: { value: term },
    });
    const button = (name: string) =>
      screen.queryByRole("button", { name: `Change the keys of ${name}` });
    expect(button(found)).toBeTruthy();
    expect(button(other)).toBeNull();
  });

  // Many keys, one key, and no keys.
  it.each(["Undo", "Rotate right", "Open settings"])(
    "should space the keys of %s evenly in their button and the button in its item",
    async (name) => {
      await renderKeyboard();
      const button = screen.getByRole("button", { name: `Change the keys of ${name}` });
      const item = button.closest(".console-keyboard__row");
      const keys = button.firstElementChild;
      if (item == null || keys == null) throw new Error("no item");
      const itemBox = item.getBoundingClientRect();
      const buttonBox = button.getBoundingClientRect();
      const keysBox = keys.getBoundingClientRect();
      const start = keysBox.left - buttonBox.left;
      expect(start).toBeGreaterThan(0);
      expect(buttonBox.right - keysBox.right).toBeCloseTo(start, 1);
      const end = itemBox.right - buttonBox.right;
      expect(end).toBeGreaterThan(0);
      expect(buttonBox.top - itemBox.top).toBeCloseTo(end, 1);
      expect(itemBox.bottom - buttonBox.bottom).toBeCloseTo(end, 1);
    },
  );

  it("should join the button that searches by keys to the end of the field", async () => {
    await renderKeyboard();
    const field = screen
      .getByPlaceholderText("Search shortcuts")
      .closest(".lyra-input");
    const reset = screen.getByRole("button", { name: "Reset all" });
    if (field == null || reset.parentElement == null) throw new Error("no field");
    const fieldBox = field.getBoundingClientRect();
    const buttonBox = screen
      .getByRole("button", { name: "Search by pressed keys" })
      .getBoundingClientRect();
    expect(buttonBox.left).toBeCloseTo(fieldBox.right, 1);
    expect(buttonBox.top).toBeCloseTo(fieldBox.top, 1);
    expect(buttonBox.height).toBeCloseTo(fieldBox.height, 1);
    // The field takes all the room that "Reset all" leaves.
    expect(reset.getBoundingClientRect().right).toBeCloseTo(
      reset.parentElement.getBoundingClientRect().right,
      1,
    );
  });

  it("should draw the warning of a taken key as large as its text", async () => {
    await renderKeyboard();
    record("Undo");
    press({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true });
    const text = screen.getByText(/runs Redo/);
    const icon = text.parentElement?.querySelector("svg");
    if (icon == null) throw new Error("no icon");
    const size = parseFloat(getComputedStyle(text).fontSize);
    expect(icon.getBoundingClientRect().height).toBeGreaterThanOrEqual(size);
  });

  it("should keep the space above a heading when the group above closes", async () => {
    await renderKeyboard();
    const [first, second] = document.querySelectorAll<HTMLElement>(
      ".console-keyboard__heading",
    );
    const space = (): number => {
      const above = first.parentElement?.lastElementChild;
      if (above == null) throw new Error("no group");
      return second.getBoundingClientRect().top - above.getBoundingClientRect().bottom;
    };
    const open = space();
    expect(open).toBeGreaterThan(0);
    fireEvent.click(within(first).getByRole("button"));
    expect(first.parentElement?.lastElementChild).toBe(first);
    expect(space()).toBeCloseTo(open, 1);
  });

  it("should center the message when no command matches", async () => {
    await renderKeyboard();
    fireEvent.change(screen.getByPlaceholderText("Search shortcuts"), {
      target: { value: "nosuchcommand" },
    });
    const list = document.querySelector(".console-keyboard__list");
    if (list == null) throw new Error("no list");
    const text = document.createRange();
    text.selectNodeContents(screen.getByText("No shortcuts match"));
    const message = text.getBoundingClientRect();
    const box = list.getBoundingClientRect();
    const x = message.left + message.width / 2 - (box.left + box.width / 2);
    expect(Math.abs(x)).toBeLessThanOrEqual(1);
  });
});
