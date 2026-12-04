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
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";
import { createConsoleWrapper } from "@/testutil";

const Undo = (): null => {
  Shortcut.useCommand(Shortcut.UNDO_COMMAND, () => {});
  return null;
};

// A focused schematic that undoes on Mod+Z, beside the sheet of the window.
const Window = ({ area }: { area?: string }): ReactElement => (
  <>
    {area != null && (
      <Shortcut.Area active name={area}>
        <Undo />
      </Shortcut.Area>
    )}
    <Command.Sheet />
  </>
);

const renderSheet = async (area?: string): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({
    client: null,
    bindings: Command.BINDINGS,
  });
  render(<Window area={area} />, { wrapper });
};

// The wrapper names Linux as the OS, so Mod is Ctrl.
const press = (init: KeyboardEventInit, target: Element = document.body): void => {
  act(() => {
    fireEvent.keyDown(target, init);
    fireEvent.keyUp(target, init);
  });
};

const toggleSheet = (): void =>
  press(
    { key: "/", code: "Slash", ctrlKey: true },
    document.activeElement ?? undefined,
  );

const headings = (): string[] =>
  [...document.querySelectorAll(".console-shortcut-sheet__heading")].map(
    (el) => el.textContent ?? "",
  );

const section = (name: string): HTMLElement => {
  const heading = [
    ...document.querySelectorAll<HTMLElement>(".console-shortcut-sheet__heading"),
  ].find((el) => el.textContent === name);
  if (heading?.parentElement == null) throw new Error(`no section ${name}`);
  return heading.parentElement;
};

const searchField = (): HTMLElement => screen.getByPlaceholderText("Search shortcuts");

describe("Command.Sheet", () => {
  it("should open on Mod+/ and list the keys of the window", async () => {
    await renderSheet();
    expect(screen.queryByText("Show keyboard shortcuts")).toBeNull();
    toggleSheet();
    const everywhere = section("Everywhere");
    const entry = within(everywhere)
      .getByText("Show keyboard shortcuts")
      .closest<HTMLElement>(".console-shortcut-sheet__entry");
    if (entry == null) throw new Error("no entry");
    expect(within(entry).getByText("Ctrl")).toBeTruthy();
    expect(within(entry).getByText("/")).toBeTruthy();
  });

  it("should list the keys of the focused area before the keys of the window", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    expect(headings().slice(0, 2)).toEqual(["Schematic", "Everywhere"]);
    expect(within(section("Schematic")).getByText("Undo")).toBeTruthy();
    expect(within(section("Everywhere")).queryByText("Undo")).toBeNull();
  });

  it("should list the mouse gestures of the focused area last", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    expect(headings().at(-1)).toEqual("Mouse");
    expect(within(section("Mouse")).getByText("Select an area")).toBeTruthy();
  });

  it("should show no mouse gestures for an area that has none", async () => {
    await renderSheet("Table");
    toggleSheet();
    expect(headings()).not.toContain("Mouse");
  });

  it("should list only the commands a key runs now", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.queryByText("Undo")).toBeNull();
  });

  it("should put the focus in the search field when it opens", async () => {
    await renderSheet();
    toggleSheet();
    expect(document.activeElement).toBe(searchField());
  });

  it("should find a shortcut by name", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    fireEvent.change(searchField(), { target: { value: "undo" } });
    expect(headings()).toEqual(["Schematic"]);
    expect(screen.queryByText("Show keyboard shortcuts")).toBeNull();
  });

  it("should say so when no shortcut matches the search", async () => {
    await renderSheet();
    toggleSheet();
    fireEvent.change(searchField(), { target: { value: "nosuchcommand" } });
    expect(screen.getByText("No shortcuts match")).toBeTruthy();
  });

  it("should find a shortcut by the keys a person presses", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
    press(
      { key: "z", code: "KeyZ", ctrlKey: true },
      screen.getByPlaceholderText("Press keys"),
    );
    expect(within(section("Schematic")).getByText("Undo")).toBeTruthy();
    expect(screen.queryByText("Show keyboard shortcuts")).toBeNull();
  });

  it("should close on Mod+/ and open with an empty search", async () => {
    await renderSheet();
    toggleSheet();
    fireEvent.change(searchField(), { target: { value: "nosuchcommand" } });
    toggleSheet();
    expect(screen.queryByText("No shortcuts match")).toBeNull();
    toggleSheet();
    expect((searchField() as HTMLInputElement).value).toEqual("");
    expect(screen.getByText("Show keyboard shortcuts")).toBeTruthy();
  });
});
