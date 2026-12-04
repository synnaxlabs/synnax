// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, project, resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Triggers } from "@/app/triggers";
import { LinePlot } from "@/feature/lineplot";
import { Project } from "@/feature/project";
import { Panel as PlatformPanel } from "@/platform/panel";
import { findTreeRow, renderLiveTree } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  awaitTextEditing,
  commitTextEdit,
  findEditableText,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const PANEL = uuid.create();
const TAB = uuid.create();
const TAB_NAME = "tab name";

// The shell mounts the Cmd+E that renames the focused tab above every tree.
const Shell = (): ReactElement => {
  Triggers.use();
  return (
    <Text.Editable
      id={PlatformPanel.tabNameID(TAB)}
      value={TAB_NAME}
      onChange={() => {}}
    />
  );
};

const focusTab = (store: TestStore): void =>
  act(() => {
    store.dispatch(
      Session.Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
    );
    store.dispatch(Session.Panel.select({ key: PANEL }));
  });

const pressRename = (target: Element): void => {
  fireEvent.keyDown(target, { code: "ControlLeft" });
  fireEvent.keyDown(target, { code: "KeyE" });
  fireEvent.keyUp(target, { code: "KeyE" });
  fireEvent.keyUp(target, { code: "ControlLeft" });
};

const isEditing = (id: string): boolean =>
  findEditableText(id).getAttribute("contenteditable") === "true";

// Renders a project tree with a line plot in it, beside the shell, with a tab focused.
const renderPlot = async () => {
  const proj = await client.projects.create({ name: uniqueName("project") });
  const plot = await client.lineplots.create({
    project: proj.key,
    name: uniqueName("plot"),
  });
  const { store } = await renderLiveTree({
    client,
    root: project.resourceID(proj.key),
    items: { ...Project.TREE_ITEMS, ...LinePlot.TREE_ITEMS },
    extra: <Shell />,
  });
  focusTab(store);
  const row = await findTreeRow(plot.name);
  return { plot, row };
};

// Renders the line plot of renderPlot selected.
const renderSelectedPlot = async () => {
  const { plot, row } = await renderPlot();
  fireEvent.click(row);
  await waitFor(() => expect(row.getAttribute("aria-selected")).toBe("true"));
  const nameID = List.itemNameID(resource.idToString(lineplot.resourceID(plot.key)));
  return { plot, nameID };
};

describe("Cmd+E", () => {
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

  it("should rename the focused tab while the focus is outside the tree", async () => {
    const { nameID } = await renderSelectedPlot();
    act(() => pressRename(document.body));
    await awaitTextEditing(PlatformPanel.tabNameID(TAB));
    expect(isEditing(nameID)).toBe(false);
  });
});
