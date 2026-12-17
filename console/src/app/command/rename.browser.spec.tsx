// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, project, query, resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it } from "vitest";

import { Command } from "@/app/command";
import { Channel } from "@/feature/channel";
import { LinePlot } from "@/feature/lineplot";
import { Panel } from "@/feature/panel";
import { Project } from "@/feature/project";
import { Panel as PlatformPanel } from "@/platform/panel";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  awaitTextEditing,
  CaptureStatuses,
  commitTextEdit,
  findEditableText,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const PANEL = uuid.create();
const TAB = uuid.create();
const TAB_NAME = "tab name";
// Longer than Text.asyncEdit retries for a name before it fails the rename.
const EDIT_GIVE_UP = TimeSpan.milliseconds(1500);

const RenameTab = (): null => {
  Shortcut.useCommand(Panel.RENAME_TAB_COMMAND, () => PlatformPanel.editTabName(TAB));
  return null;
};

// The focused tab, which renames its name on Mod+E and F2 as its tab commands do. Its
// area sits deeper than the tree's, so only the focus lets the tree win.
const Shell = (): ReactElement => (
  <Shortcut.Area active>
    <Shortcut.Area active>
      <RenameTab />
      <Text.Editable
        id={PlatformPanel.tabNameID(TAB)}
        value={TAB_NAME}
        onChange={() => {}}
      />
    </Shortcut.Area>
  </Shortcut.Area>
);

const focusTab = (store: TestStore): void =>
  act(() => {
    store.dispatch(
      Session.Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
    );
    store.dispatch(Session.Panel.select({ key: PANEL }));
  });

const pressModE = (target: Element): void => {
  fireEvent.keyDown(target, { key: "Control", code: "ControlLeft", ctrlKey: true });
  fireEvent.keyDown(target, { key: "e", code: "KeyE", ctrlKey: true });
  fireEvent.keyUp(target, { key: "e", code: "KeyE", ctrlKey: true });
  fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
};

const pressF2 = (target: Element): void => {
  fireEvent.keyDown(target, { key: "F2", code: "F2" });
  fireEvent.keyUp(target, { key: "F2", code: "F2" });
};

const isEditing = (id: string): boolean =>
  findEditableText(id).getAttribute("contenteditable") === "true";

// Opens the command palette on a click, which leaves the focus where it was.
const PaletteOnClick = (): ReactElement => {
  const [open, setOpen] = useState(false);
  const [value, setValue] = useState(">");
  if (!open) return <button onClick={() => setOpen(true)}>Open palette</button>;
  return (
    <Command.List value={value} onChange={setValue} inputPlaceholder={<>Search</>} />
  );
};

// Renders a project tree with a line plot in it, beside the shell and extra, with a tab
// focused.
const renderPlot = async (extra?: ReactElement) => {
  const proj = await client.projects.create({ name: uniqueName("project") });
  const plot = await client.lineplots.create({
    project: proj.key,
    name: uniqueName("plot"),
  });
  const { store } = await renderLiveTree({
    client,
    root: project.resourceID(proj.key),
    items: { ...Project.TREE_ITEMS, ...LinePlot.TREE_ITEMS },
    extra: (
      <>
        <Shell />
        {extra}
      </>
    ),
    bindings: Command.BINDINGS,
  });
  focusTab(store);
  const row = await findTreeRow(plot.name);
  return { plot, row };
};

// Renders the line plot of renderPlot selected.
const renderSelectedPlot = async (extra?: ReactElement) => {
  const { plot, row } = await renderPlot(extra);
  fireEvent.click(row);
  await waitFor(() => expect(row.getAttribute("aria-selected")).toBe("true"));
  const nameID = List.itemNameID(resource.idToString(lineplot.resourceID(plot.key)));
  return { plot, nameID };
};

describe.each([
  { keys: "Mod+E", pressRename: pressModE },
  { keys: "F2", pressRename: pressF2 },
])("$keys", ({ pressRename }) => {
  it("should rename the selected tree item in place while the tree has focus", async () => {
    const { plot, nameID } = await renderSelectedPlot();
    const tree = screen.getByRole("tree");
    act(() => tree.focus());
    act(() => pressRename(tree));
    const editor = await awaitTextEditing(nameID);
    expect(isEditing(PlatformPanel.tabNameID(TAB))).toBe(false);
    const renamed = uniqueName("renamed");
    act(() => commitTextEdit(editor, renamed));
    await waitFor(async () =>
      expect((await client.lineplots.retrieve(plot.key)).name).toBe(renamed),
    );
  });

  it("should rename nothing while the tree has the focus and no item is selected", async () => {
    await renderPlot();
    const tree = screen.getByRole("tree");
    act(() => tree.focus());
    act(() => pressRename(tree));
    expect(isEditing(PlatformPanel.tabNameID(TAB))).toBe(false);
  });

  it("should leave the name of a built-in channel alone", async () => {
    // Clients cannot create built-in channels, so this reads one the Core made.
    const [ch] = await client.channels.retrieve({ builtin: true, limit: 1 });
    assertDefined(ch);
    const host = createHostItems((c) => [
      Tree.createSource(c.channels, query.keysRequest([ch.key]), (r) =>
        Tree.toResource("channel")(r.payload),
      ),
    ]);
    let statuses: Status.NotificationSpec[] = [];
    const { store } = await renderLiveTree({
      client,
      root: HOST_ID,
      items: { ...Channel.TREE_ITEMS, ...host },
      bindings: Command.BINDINGS,
      extra: (
        <>
          <Shell />
          <CaptureStatuses onStatuses={(s) => (statuses = s)} />
        </>
      ),
    });
    focusTab(store);
    const row = await findTreeRow(ch.name);
    fireEvent.click(row);
    await waitFor(() => expect(row.getAttribute("aria-selected")).toBe("true"));
    const tree = screen.getByRole("tree");
    act(() => tree.focus());
    act(() => pressRename(tree));
    // A rename of the read-only name fails once the edit gives up, as a status.
    await act(async () => await sleep.sleep(EDIT_GIVE_UP));
    expect(statuses).toEqual([]);
    expect(isEditing(PlatformPanel.tabNameID(TAB))).toBe(false);
  });

  it("should leave the tree's Rename out of the palette, which takes the focus", async () => {
    await renderSelectedPlot(<PaletteOnClick />);
    const tree = screen.getByRole("tree");
    act(() => tree.focus());
    fireEvent.click(screen.getByText("Open palette"));
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: ">Rename" } });
    expect(await screen.findByText("Rename tab")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("should rename the focused tab while the focus is outside the tree", async () => {
    const { nameID } = await renderSelectedPlot();
    act(() => pressRename(document.body));
    await awaitTextEditing(PlatformPanel.tabNameID(TAB));
    expect(isEditing(nameID)).toBe(false);
  });
});

describe("F2", () => {
  it("should rename nothing while a text field has the focus", async () => {
    const { nameID } = await renderSelectedPlot(<input aria-label="Field" />);
    const field = screen.getByRole("textbox", { name: "Field" });
    act(() => field.focus());
    act(() => pressF2(field));
    expect(isEditing(nameID)).toBe(false);
    expect(isEditing(PlatformPanel.tabNameID(TAB))).toBe(false);
  });
});
