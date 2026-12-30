// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  lineplot,
  type project,
  type resource,
  schematic,
  table,
} from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Diagram } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import { Command } from "@/app/command";
import { Panel } from "@/app/panel";
import { Settings } from "@/app/settings";
import { Command as FeatureCommand } from "@/feature/command";
import { focusResource, primePanel } from "@/platform/panel/testutil";
import { Session } from "@/session";
import { createConsoleWrapper, type TestStore } from "@/testutil";

interface ProvideProps {
  command: string;
  onRun?: () => void;
}

const Provide = ({ command, onRun = () => {} }: ProvideProps): null => {
  Shortcut.useCommand(command, onRun);
  return null;
};

// A focused schematic that undoes on Mod+Z and fits the view on Shift+1, beside the
// sheet of the window.
const Window = ({
  area,
  children,
}: PropsWithChildren<{ area?: string }>): ReactElement => (
  <>
    {children}
    {area != null && (
      <Shortcut.Area active name={area}>
        <Provide command={Shortcut.UNDO_COMMAND} />
        <Provide command={Diagram.ZOOM_COMMANDS.fit} />
      </Shortcut.Area>
    )}
    <Command.Sheet />
  </>
);

const renderSheet = async (area?: string, children?: ReactNode): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({
    client: null,
    bindings: Command.BINDINGS,
  });
  render(<Window area={area}>{children}</Window>, { wrapper });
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
    expect(screen.getByRole("dialog", { name: "Keyboard shortcuts" })).toBeTruthy();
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

  it("should list only the commands a key runs now", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.queryByText("Undo")).toBeNull();
  });

  it("should scroll a long list down, never across", async () => {
    await renderSheet(
      undefined,
      <Shortcut.Area active name="Schematic">
        {Object.keys(Command.BINDINGS)
          .filter((command) => command !== FeatureCommand.SHEET_COMMAND)
          .map((command) => (
            <Provide key={command} command={command} />
          ))}
      </Shortcut.Area>,
    );
    toggleSheet();
    const body = document.querySelector(".console-shortcut-sheet__body");
    if (body == null) throw new Error("no body");
    expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
    expect(body.scrollWidth).toBeLessThanOrEqual(body.clientWidth);
  });

  it("should keep its size while a search narrows the list", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    const dialog = document.querySelector(".console-shortcut-sheet__dialog");
    if (dialog == null) throw new Error("no dialog");
    const { height } = dialog.getBoundingClientRect();
    fireEvent.change(searchField(), { target: { value: "undo" } });
    expect(dialog.getBoundingClientRect().height).toEqual(height);
  });

  it("should size the search icon to the search text", async () => {
    await renderSheet();
    toggleSheet();
    const icon = document.querySelector(".lyra-icon--search");
    if (icon == null) throw new Error("no search icon");
    const text = parseFloat(getComputedStyle(searchField()).fontSize);
    expect(icon.getBoundingClientRect().height).toBeCloseTo(text, 0);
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

  it("should center the message when no shortcut matches", async () => {
    await renderSheet();
    toggleSheet();
    fireEvent.change(searchField(), { target: { value: "nosuchcommand" } });
    const body = document.querySelector(".console-shortcut-sheet__body");
    if (body == null) throw new Error("no body");
    const text = document.createRange();
    text.selectNodeContents(screen.getByText("No shortcuts match"));
    const message = text.getBoundingClientRect();
    const box = body.getBoundingClientRect();
    const style = getComputedStyle(body);
    const top = box.top + parseFloat(style.paddingTop);
    const bottom = box.bottom - parseFloat(style.paddingBottom);
    const x = message.left + message.width / 2 - (box.left + box.width / 2);
    const y = message.top + message.height / 2 - (top + bottom) / 2;
    expect(Math.abs(x)).toBeLessThanOrEqual(1);
    expect(Math.abs(y)).toBeLessThanOrEqual(1);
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

  it("should find a shortcut by any chord of the pressed keys", async () => {
    await renderSheet("Schematic");
    toggleSheet();
    fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
    // Shift and 1 on a US keyboard type "!", and the binding is "Shift+1".
    press(
      { key: "!", code: "Digit1", shiftKey: true },
      screen.getByPlaceholderText("Press keys"),
    );
    expect(within(section("Schematic")).getByText("Zoom to fit")).toBeTruthy();
    expect(screen.queryByText("Undo")).toBeNull();
  });

  it("should close on Escape", async () => {
    await renderSheet();
    toggleSheet();
    press({ key: "Escape", code: "Escape" }, searchField());
    expect(screen.queryByPlaceholderText("Search shortcuts")).toBeNull();
  });

  it("should close and change the keys while the window can change them", async () => {
    const changeKeys = vi.fn();
    await renderSheet(
      undefined,
      <Provide command={Settings.OPEN_KEYBOARD_COMMAND} onRun={changeKeys} />,
    );
    toggleSheet();
    fireEvent.click(screen.getByText("Change keys"));
    expect(changeKeys).toHaveBeenCalledOnce();
    expect(screen.queryByPlaceholderText("Search shortcuts")).toBeNull();
  });

  // The window provides the command only while it shows the workspace, where a tab can
  // open, so the button stays out of the login screen and the project splash.
  it("should not offer to change the keys while the window cannot change them", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.getByText("Show keyboard shortcuts")).toBeTruthy();
    expect(screen.queryByText("Change keys")).toBeNull();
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

  describe("mouse gestures", () => {
    const client = createTestClient();

    // Focuses a tab of the resource in the selected panel, beside the sheet and the tab
    // types of the Console.
    const renderFocused = async (
      id: resource.ID,
      {
        project,
        setup,
      }: { project?: project.Key; setup?: (store: TestStore) => void } = {},
    ): Promise<void> => {
      const { wrapper, store } = await createConsoleWrapper({
        client,
        bindings: Command.BINDINGS,
      });
      const { panelKey } = await focusResource(client, store, id, project);
      await primePanel(wrapper, panelKey);
      setup?.(store);
      await act(async () => {
        render(
          <Panel.Context>
            <Command.Sheet />
          </Panel.Context>,
          { wrapper },
        );
      });
    };

    const createPlot = async (): Promise<lineplot.LinePlot> =>
      await client.linePlots.create({
        project: await createPanelProject(client),
        name: uniqueName("plot"),
      });

    // The keys of each binding of the gesture, such as ["ShiftDrag", "Middle drag"].
    const gestureKeys = (name: string): string[] => {
      const entry = within(section("Mouse"))
        .getByText(name)
        .closest<HTMLElement>(".console-shortcut-sheet__entry");
      if (entry == null) throw new Error(`no gesture ${name}`);
      return [...entry.querySelectorAll(".lyra-shortcut__keys")].map(
        (el) => el.textContent ?? "",
      );
    };

    it("should list the gestures of a line plot in its default mode last", async () => {
      const { key, project } = await createPlot();
      await renderFocused(lineplot.resourceID(key), { project });
      toggleSheet();
      expect(headings().at(-1)).toEqual("Mouse");
      expect(gestureKeys("Zoom to an area")).toEqual(["Drag"]);
      expect(gestureKeys("Pan")).toEqual(["ShiftDrag", "Middle drag"]);
      expect(gestureKeys("Select a span")).toEqual(["AltDrag", "Right drag"]);
    });

    it("should list the gestures of the mode the line plot is in", async () => {
      const { key, project } = await createPlot();
      await renderFocused(lineplot.resourceID(key), {
        project,
        setup: (store) =>
          store.dispatch(Session.LinePlot.setViewportMode({ key, mode: "pan" })),
      });
      toggleSheet();
      expect(gestureKeys("Pan")).toEqual(["Drag", "Middle drag"]);
      expect(gestureKeys("Zoom to an area")).toEqual(["ShiftDrag"]);
      expect(gestureKeys("Select a span")).toEqual(["AltDrag"]);
    });

    // The name of each gesture, in the order the sheet lists them.
    const gestureNames = (): string[] =>
      [...section("Mouse").querySelectorAll(".console-shortcut-sheet__name")].map(
        (el) => el.textContent ?? "",
      );

    const createSchematic = async (): Promise<schematic.Schematic> =>
      await client.schematics.create({
        project: await createPanelProject(client),
        name: uniqueName("schematic"),
      });

    const createArc = async (): Promise<arc.Key> =>
      (
        await client.arcs.create({
          name: uniqueName("arc"),
          type: "automation",
          source: { mode: "text" },
        })
      ).key;

    it("should list the selection gestures of a schematic a person can edit", async () => {
      const { key, project } = await createSchematic();
      await renderFocused(schematic.resourceID(key), { project });
      toggleSheet();
      expect(gestureNames()).toEqual([
        "Select an area",
        "Add to or remove from the selection",
        "Pan",
        "Zoom",
        "Fit to view",
      ]);
    });

    it("should list only pan, zoom, and fit for a schematic in view mode", async () => {
      const { key, project } = await createSchematic();
      await renderFocused(schematic.resourceID(key), {
        project,
        setup: (store) =>
          store.dispatch(Session.Schematic.setEditable({ key, editable: false })),
      });
      toggleSheet();
      expect(gestureNames()).toEqual(["Pan", "Zoom", "Fit to view"]);
    });

    it("should show no gestures for an Arc in text mode", async () => {
      await renderFocused(arc.resourceID(await createArc()));
      toggleSheet();
      expect(headings()).toContain("Everywhere");
      expect(headings()).not.toContain("Mouse");
    });

    it("should show no gestures for a tab type that has none", async () => {
      const created = await client.tables.create({
        project: await createPanelProject(client),
        name: uniqueName("table"),
      });
      await renderFocused(table.resourceID(created.key), {
        project: created.project,
      });
      toggleSheet();
      expect(headings()).toContain("Everywhere");
      expect(headings()).not.toContain("Mouse");
    });
  });
});
