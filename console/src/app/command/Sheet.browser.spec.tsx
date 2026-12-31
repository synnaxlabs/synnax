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
import { scrollGaps } from "@synnaxlabs/lyra/styletest";
import { Diagram } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type ReactElement, type ReactNode, useRef } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page } from "vitest/browser";

import { Command } from "@/app/command";
import { Palette } from "@/app/palette";
import { Panel } from "@/app/panel";
import { Settings } from "@/app/settings";
import { ContextMenu } from "@/platform/context-menu";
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

// A focused canvas that undoes on Mod+Z and fits the view on Shift+1.
const Canvas = (): ReactElement => (
  <Shortcut.Area active>
    <Provide command={Shortcut.UNDO_COMMAND} />
    <Provide command={Diagram.ZOOM_COMMANDS.fit} />
  </Shortcut.Area>
);

// A canvas that takes keys only while it holds the focus, as a schematic does.
const FocusedCanvas = (): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  return (
    <Shortcut.Area active focus={ref}>
      <div ref={ref} tabIndex={-1} aria-label="Canvas" />
      <Provide command={Diagram.ZOOM_COMMANDS.fit} />
    </Shortcut.Area>
  );
};

// The commands of a schematic in edit mode, the view with the most keys.
const Schematic = (): ReactElement => (
  <Shortcut.Area active>
    {Object.keys(Command.BINDINGS)
      .filter((command) => /^(schematic|diagram)_/.test(command))
      .map((command) => (
        <Provide key={command} command={command} />
      ))}
  </Shortcut.Area>
);

// Every command that has keys, but the one that opens the sheet.
const Everything = (): ReactElement => (
  <Shortcut.Area active>
    {Object.keys(Command.BINDINGS)
      .filter((command) => !command.startsWith("shortcut_sheet_"))
      .map((command) => (
        <Provide key={command} command={command} />
      ))}
  </Shortcut.Area>
);

const renderSheet = async (
  view?: ReactNode,
  bindings: Record<string, string[]> = Command.BINDINGS,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: null, bindings });
  render(
    <>
      {view}
      <Command.Sheet />
    </>,
    { wrapper },
  );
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

const sections = (): HTMLElement[] => [
  ...document.querySelectorAll<HTMLElement>(".console-shortcut-sheet__section"),
];

const section = (name: string): HTMLElement => {
  const found = sections().find(
    (el) => el.querySelector(".console-shortcut-sheet__heading")?.textContent === name,
  );
  if (found == null) throw new Error(`no section ${name}`);
  return found;
};

const get = (selector: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(selector);
  if (el == null) throw new Error(`no ${selector}`);
  return el;
};

const entryOf = (name: string): HTMLElement => {
  const entry = screen
    .getByText(name)
    .closest<HTMLElement>(".console-shortcut-sheet__entry");
  if (entry == null) throw new Error(`no entry ${name}`);
  return entry;
};

/** The names of the entries that no search fades, in the order the sheet lists them. */
const matched = (): string[] =>
  [
    ...document.querySelectorAll(
      ".console-shortcut-sheet__entry:not(.console-shortcut-sheet__entry--faded)",
    ),
  ].map((el) => el.querySelector(".console-shortcut-sheet__name")?.textContent ?? "");

const searchField = (): HTMLElement => screen.getByPlaceholderText("Search shortcuts");

const searchFor = (term: string): void => {
  fireEvent.change(searchField(), { target: { value: term } });
};

/** Resizes the window until the test finishes. */
const setSize = async (width: number, height: number): Promise<void> => {
  const { innerWidth, innerHeight } = window;
  await page.viewport(width, height);
  onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
};

const EDIT_KEYS = <Provide command={Settings.OPEN_KEYBOARD_COMMAND} />;

describe("Command.Sheet", () => {
  it("should open on Mod+/ and list the keys of the window", async () => {
    await renderSheet();
    expect(screen.queryByText("Show keyboard shortcuts")).toBeNull();
    toggleSheet();
    const entry = within(entryOf("Show keyboard shortcuts"));
    expect(entry.getByText("Ctrl")).toBeTruthy();
    expect(entry.getByText("/")).toBeTruthy();
  });

  it("should be a dialog named Keyboard shortcuts", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.getByRole("dialog", { name: "Keyboard shortcuts" })).toBeTruthy();
  });

  it("should group the keys by what the commands are for", async () => {
    await renderSheet(<Canvas />);
    toggleSheet();
    expect(headings()).toEqual(["Edit", "View", "General"]);
    expect(within(section("Edit")).getByText("Undo")).toBeTruthy();
    expect(within(section("View")).getByText("Zoom to fit")).toBeTruthy();
    expect(
      within(section("General")).getByText("Show keyboard shortcuts"),
    ).toBeTruthy();
  });

  it("should put the groups of a view before those of every view", async () => {
    await renderSheet(<Everything />);
    toggleSheet();
    expect(headings()).toEqual([
      "Arrange",
      "Order",
      "Selection",
      "Edit",
      "View",
      "Tabs",
      "General",
      "Toolbars",
    ]);
  });

  it("should list only the commands a key runs now", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.queryByText("Undo")).toBeNull();
  });

  it("should list the same keys from the command palette as from its keys", async () => {
    await renderSheet(
      <>
        <FocusedCanvas />
        <Palette.Palette />
      </>,
    );
    screen.getByLabelText("Canvas").focus();
    toggleSheet();
    await screen.findByText("Zoom to fit");
    const listed = matched();
    toggleSheet();
    await waitFor(() => expect(headings()).toEqual([]));
    press({ key: "P", code: "KeyP", ctrlKey: true, shiftKey: true });
    fireEvent.click(await screen.findByText("Show keyboard shortcuts"));
    await waitFor(() => expect(headings()).not.toEqual([]));
    expect(matched()).toEqual(listed);
  });

  describe("layout", () => {
    it.each([
      ["few keys in the smallest window", <Canvas key="canvas" />, 625, 425],
      ["few keys", <Canvas key="canvas" />, 1080, 720],
      ["many keys in the smallest window", <Schematic key="schematic" />, 625, 425],
      ["many keys", <Schematic key="schematic" />, 1400, 860],
    ])(
      "should fit the title, the search, and the buttons with %s",
      async (_, view, width, height) => {
        await setSize(width, height);
        await renderSheet(
          <>
            {view}
            {EDIT_KEYS}
          </>,
        );
        toggleSheet();
        const frame = get(".console-shortcut-sheet__dialog");
        // A tall dialog moves up one frame after it opens.
        await waitFor(() =>
          expect(frame.getBoundingClientRect().bottom).toBeLessThanOrEqual(height),
        );
        const dialog = frame.getBoundingClientRect();
        expect(dialog.left).toBeGreaterThanOrEqual(0);
        expect(dialog.right).toBeLessThanOrEqual(width);
        const boxOf = (el: Element) => {
          const rect = el.getBoundingClientRect();
          expect(rect.left).toBeGreaterThanOrEqual(dialog.left);
          expect(rect.right).toBeLessThanOrEqual(dialog.right);
          return rect;
        };
        const title = boxOf(screen.getByText("Keyboard shortcuts"));
        const close = boxOf(screen.getByRole("button", { name: "Close" }));
        const field = boxOf(get(".console-shortcut-sheet__search"));
        const edit = boxOf(screen.getByRole("button", { name: "Edit shortcuts" }));
        expect(title.right).toBeLessThanOrEqual(close.left);
        expect(field.top).toBeGreaterThanOrEqual(Math.max(title.bottom, close.bottom));
        expect(field.right).toBeLessThan(edit.left);
        expect(edit.height).toEqual(field.height);
        const byKeys = boxOf(
          screen.getByRole("button", { name: "Search by pressed keys" }),
        );
        expect(byKeys.right).toBeCloseTo(field.right, 1);
        expect(byKeys.height).toEqual(field.height);
        const input = searchField();
        const context = document.createElement("canvas").getContext("2d");
        if (context == null) throw new Error("no canvas");
        context.font = getComputedStyle(input).font;
        expect(input.clientWidth).toBeGreaterThanOrEqual(
          Math.ceil(context.measureText("Search shortcuts").width),
        );
      },
    );

    it("should show a name whole beside wide keys", async () => {
      await setSize(900, 600);
      await renderSheet(<Schematic />, {
        ...Command.BINDINGS,
        [Diagram.TOGGLE_LOCK_COMMAND]: ["Mod+Shift+L", "Mod+Alt+Shift+Backspace"],
      });
      toggleSheet();
      const entry = entryOf("Lock or unlock selection");
      const [name, keys] = entry.children;
      const text = document.createRange();
      text.selectNodeContents(name);
      const rect = text.getBoundingClientRect();
      const box = entry.getBoundingClientRect();
      // Keys that do not wrap draw past the start of their box, over the name.
      for (const key of keys.children)
        expect(key.getBoundingClientRect().left).toBeGreaterThanOrEqual(rect.right);
      expect(rect.top).toBeGreaterThanOrEqual(box.top);
      expect(rect.bottom).toBeLessThanOrEqual(box.bottom);
      expect(box.height).toBeGreaterThan(
        entryOf("Group selection").getBoundingClientRect().height,
      );
    });

    const countColumns = (): number =>
      new Set(sections().map((el) => el.getBoundingClientRect().left)).size;

    it("should add columns as the list grows, up to three", async () => {
      await setSize(1400, 860);
      await renderSheet(<Canvas />);
      toggleSheet();
      expect(countColumns()).toEqual(1);
      cleanup();
      await renderSheet(<Schematic />);
      toggleSheet();
      expect(countColumns()).toEqual(3);
    });

    it("should show every key of a schematic with no scroll", async () => {
      await setSize(1400, 860);
      await renderSheet(<Schematic />);
      toggleSheet();
      const body = get(".console-shortcut-sheet__body");
      expect(body.scrollHeight).toEqual(body.clientHeight);
    });

    it("should keep two columns beside a scrollbar in the smallest window", async () => {
      await setSize(625, 425);
      await renderSheet(<Schematic />);
      toggleSheet();
      expect(countColumns()).toEqual(2);
    });

    it("should scroll a long list down in a short window, never across", async () => {
      await setSize(625, 425);
      await renderSheet(<Schematic />);
      toggleSheet();
      const body = get(".console-shortcut-sheet__body");
      expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
      expect(body.scrollWidth).toEqual(body.clientWidth);
    });

    it("should keep the place of its columns when it starts to scroll", async () => {
      await renderSheet(<Schematic />);
      toggleSheet();
      const { fits, scrolls } = scrollGaps(
        get(".console-shortcut-sheet__columns"),
        get(".console-shortcut-sheet__body"),
      );
      expect(scrolls).toEqual(fits);
      expect(fits.right).toBe(fits.left);
    });
  });

  describe("search", () => {
    it("should put the focus in the search field when it opens", async () => {
      await renderSheet();
      toggleSheet();
      expect(document.activeElement).toBe(searchField());
    });

    it("should fade the entries that do not match, and move none", async () => {
      await renderSheet(<Canvas />);
      toggleSheet();
      const tops = (): number[] =>
        [...document.querySelectorAll(".console-shortcut-sheet__entry")].map(
          (el) => el.getBoundingClientRect().top,
        );
      const before = tops();
      const { height } = get(".console-shortcut-sheet__dialog").getBoundingClientRect();
      searchFor("undo");
      expect(matched()).toEqual(["Undo"]);
      await waitFor(() =>
        expect(getComputedStyle(entryOf("Zoom to fit")).opacity).toEqual("0.25"),
      );
      expect(getComputedStyle(entryOf("Undo")).opacity).toEqual("1");
      expect(tops()).toEqual(before);
      expect(
        get(".console-shortcut-sheet__dialog").getBoundingClientRect().height,
      ).toEqual(height);
    });

    it("should find a command by a word that is not in its name", async () => {
      await renderSheet(<Schematic />);
      toggleSheet();
      searchFor("mirror");
      expect(matched()).toEqual(["Flip horizontal", "Flip vertical"]);
    });

    it("should find a command that has no keys here by another word", async () => {
      await renderSheet(<Canvas />);
      toggleSheet();
      searchFor("mirror");
      expect(screen.getByText("Flip horizontal")).toBeTruthy();
      expect(screen.queryByText("No shortcuts match")).toBeNull();
    });

    it("should fade the heading of a group with no match", async () => {
      await renderSheet(<Canvas />);
      toggleSheet();
      searchFor("undo");
      const faded = [
        ...document.querySelectorAll(".console-shortcut-sheet__heading--faded"),
      ].map((el) => el.textContent);
      expect(faded).toEqual(["View", "General"]);
    });

    it("should scroll to the first match in a short window", async () => {
      await setSize(625, 425);
      await renderSheet(<Schematic />);
      toggleSheet();
      const body = get(".console-shortcut-sheet__body");
      expect(
        entryOf("Show keyboard shortcuts").getBoundingClientRect().top,
      ).toBeGreaterThan(body.getBoundingClientRect().bottom);
      searchFor("show keyboard");
      const entry = entryOf("Show keyboard shortcuts").getBoundingClientRect();
      const box = body.getBoundingClientRect();
      expect(entry.top).toBeGreaterThanOrEqual(box.top);
      expect(entry.bottom).toBeLessThanOrEqual(box.bottom);
    });

    it("should center a message when no shortcut matches", async () => {
      await renderSheet();
      toggleSheet();
      searchFor("no such command");
      expect(
        entryOf("Show keyboard shortcuts").checkVisibility({
          visibilityProperty: true,
        }),
      ).toBe(false);
      const text = document.createRange();
      text.selectNodeContents(screen.getByText("No shortcuts match"));
      const message = text.getBoundingClientRect();
      const box = get(".console-shortcut-sheet__body").getBoundingClientRect();
      const x = message.left + message.width / 2 - (box.left + box.width / 2);
      const y = message.top + message.height / 2 - (box.top + box.height / 2);
      expect(Math.abs(x)).toBeLessThanOrEqual(1);
      expect(Math.abs(y)).toBeLessThanOrEqual(1);
    });

    it("should show the message in a list that is scrolled down", async () => {
      await setSize(625, 425);
      await renderSheet(<Schematic />);
      toggleSheet();
      searchFor("show keyboard");
      const body = get(".console-shortcut-sheet__body");
      expect(body.scrollTop).toBeGreaterThan(0);
      searchFor("no such command");
      const message = screen.getByText("No shortcuts match").getBoundingClientRect();
      const box = body.getBoundingClientRect();
      expect(message.top).toBeGreaterThanOrEqual(box.top);
      expect(message.bottom).toBeLessThanOrEqual(box.bottom);
    });

    describe("keys that do not work now", () => {
      // What to do first and the names under it, for each heading the search shows.
      const instructions = (): Record<string, string[]> =>
        Object.fromEntries(
          [...document.querySelectorAll(".console-shortcut-sheet__requirement")].map(
            (heading) => [
              heading.textContent,
              [
                ...(heading.parentElement?.querySelectorAll(
                  ".console-shortcut-sheet__name",
                ) ?? []),
              ].map((el) => el.textContent ?? ""),
            ],
          ),
        );

      it("should say what to do first to use them", async () => {
        await renderSheet(<Canvas />);
        toggleSheet();
        searchFor("rotate");
        expect(instructions()).toEqual({
          "Edit a schematic and click its canvas to use:": [
            "Rotate right",
            "Rotate left",
          ],
        });
        expect(screen.queryByText("No shortcuts match")).toBeNull();
        expect(within(entryOf("Rotate right")).getByText("R")).toBeTruthy();
      });

      it("should name the command that has their keys", async () => {
        await renderSheet(<Schematic />);
        toggleSheet();
        searchFor("arcs");
        expect(instructions()).toEqual({
          "Align left uses these keys here:": ["Toggle Arcs toolbar"],
        });
      });

      // Mod+E renames the item of a toolbar while the toolbar has the focus.
      it("should say what to do first when another command has their keys", async () => {
        await renderSheet(<Provide command={ContextMenu.RENAME_COMMAND} />);
        toggleSheet();
        searchFor("rename tab");
        expect(instructions()).toEqual({
          "Click a tab that you can rename to use:": ["Rename tab"],
        });
      });

      // "Show keyboard shortcuts" always works, and "cut" is in the middle of its name.
      it("should match only the start of a word", async () => {
        await renderSheet(<Canvas />);
        toggleSheet();
        searchFor("cut");
        expect(instructions()).toEqual({
          "Select symbols or text in a field to use:": ["Cut"],
        });
      });

      it("should leave out a command whose keys a person removed", async () => {
        await renderSheet(<Canvas />, {
          ...Command.BINDINGS,
          schematic_rotate_right: [],
        });
        toggleSheet();
        searchFor("rotate");
        expect(instructions()).toEqual({
          "Edit a schematic and click its canvas to use:": ["Rotate left"],
        });
      });

      it("should find them by the keys a person presses", async () => {
        await renderSheet(<Canvas />);
        toggleSheet();
        fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
        press(
          { key: "b", code: "KeyB", ctrlKey: true },
          screen.getByPlaceholderText("Press keys"),
        );
        expect(instructions()).toEqual({
          "Edit a table and click a cell to use:": ["Make text bold"],
        });
      });

      it("should not show them beside a match that works now", async () => {
        await renderSheet(<Canvas />);
        toggleSheet();
        searchFor("zoom");
        expect(matched()).toEqual(["Zoom to fit"]);
        expect(instructions()).toEqual({});
      });

      it("should keep the size of the dialog and scroll a long list down", async () => {
        await setSize(900, 600);
        await renderSheet(<Canvas />);
        toggleSheet();
        const size = (): number[] => {
          const { width, height } = get(
            ".console-shortcut-sheet__dialog",
          ).getBoundingClientRect();
          return [width, height];
        };
        const before = size();
        searchFor("select");
        expect(Object.keys(instructions()).length).toBeGreaterThan(5);
        expect(size()).toEqual(before);
        const body = get(".console-shortcut-sheet__body--unavailable");
        expect(body.scrollHeight).toBeGreaterThan(body.clientHeight);
        expect(body.scrollWidth).toEqual(body.clientWidth);
      });
    });

    it("should find a shortcut by the keys a person presses", async () => {
      await renderSheet(<Canvas />);
      toggleSheet();
      fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
      const field = screen.getByPlaceholderText("Press keys");
      expect(document.activeElement).toBe(field);
      press({ key: "z", code: "KeyZ", ctrlKey: true }, field);
      expect(matched()).toEqual(["Undo"]);
    });

    it("should find a shortcut by any chord of the pressed keys", async () => {
      await renderSheet(<Canvas />);
      toggleSheet();
      fireEvent.click(screen.getByRole("button", { name: "Search by pressed keys" }));
      // Shift and 1 on a US keyboard type "!", and the binding is "Shift+1".
      press(
        { key: "!", code: "Digit1", shiftKey: true },
        screen.getByPlaceholderText("Press keys"),
      );
      expect(matched()).toEqual(["Zoom to fit"]);
    });
  });

  it("should close on Escape", async () => {
    await renderSheet();
    toggleSheet();
    press({ key: "Escape", code: "Escape" }, searchField());
    expect(screen.queryByPlaceholderText("Search shortcuts")).toBeNull();
  });

  it("should close and edit the shortcuts while the window can edit them", async () => {
    const editShortcuts = vi.fn();
    await renderSheet(
      <Provide command={Settings.OPEN_KEYBOARD_COMMAND} onRun={editShortcuts} />,
    );
    toggleSheet();
    fireEvent.click(screen.getByText("Edit shortcuts"));
    expect(editShortcuts).toHaveBeenCalledOnce();
    expect(screen.queryByPlaceholderText("Search shortcuts")).toBeNull();
  });

  // The window provides the command only while it shows the workspace, where a tab can
  // open, so the button stays out of the login screen and the project splash.
  it("should not offer to edit the shortcuts while the window cannot", async () => {
    await renderSheet();
    toggleSheet();
    expect(screen.getByText("Show keyboard shortcuts")).toBeTruthy();
    expect(screen.queryByText("Edit shortcuts")).toBeNull();
  });

  it("should close on Mod+/ and open with an empty search", async () => {
    await renderSheet();
    toggleSheet();
    searchFor("no such command");
    toggleSheet();
    expect(screen.queryByText("No shortcuts match")).toBeNull();
    toggleSheet();
    expect((searchField() as HTMLInputElement).value).toEqual("");
    expect(matched()).toContain("Show keyboard shortcuts");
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

    it("should list the gestures of a line plot before the keys of every view", async () => {
      const { key, project } = await createPlot();
      await renderFocused(lineplot.resourceID(key), { project });
      toggleSheet();
      expect(headings()).toEqual(["Mouse", "General"]);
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
      expect(headings()).toContain("General");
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
      expect(headings()).toContain("General");
      expect(headings()).not.toContain("Mouse");
    });
  });
});
