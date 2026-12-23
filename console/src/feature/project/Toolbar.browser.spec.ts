// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Project } from "@/feature/project";
import { Selector } from "@/platform/selector";
import { findTreeRow, renderToolbar } from "@/platform/tree/testutil";
import { Session } from "@/session";
import { getIconButton, resolveFocusedTab, withSelectedProject } from "@/testutil";

const client = createTestClient();

const createProject = async () =>
  await client.projects.create({ name: uniqueName("project") });

// Production mounts the toolbar inside the project guard, so a project is selected.
const renderFor = async (key: string) =>
  await renderToolbar(Project.TOOLBAR.content, {
    client,
    items: Project.TREE_ITEMS,
    preloadedState: withSelectedProject(key),
  });

describe("visualizations toolbar", () => {
  it("should list only the open project's folders and loose visualizations", async () => {
    const open = await createProject();
    const other = await createProject();
    const folder = await client.groups.create({
      parent: project.resourceID(open.key),
      name: uniqueName("folder"),
    });
    const s = await client.schematics.create({
      project: open.key,
      name: uniqueName("schematic"),
    });
    const elsewhere = await client.lineplots.create({
      project: other.key,
      name: uniqueName("plot"),
    });
    await renderFor(open.key);
    expect(await findTreeRow(folder.name)).toBeTruthy();
    expect(await findTreeRow(s.name)).toBeTruthy();
    expect(screen.queryByText(elsewhere.name)).toBeNull();
    expect(screen.queryByText(open.name)).toBeNull();
  });

  it("should list the new project's visualizations after a project switch", async () => {
    const first = await createProject();
    const second = await createProject();
    const a = await client.logs.create({ project: first.key, name: uniqueName("log") });
    const b = await client.logs.create({
      project: second.key,
      name: uniqueName("log"),
    });
    const { store } = await renderFor(first.key);
    expect(await findTreeRow(a.name)).toBeTruthy();
    act(() => {
      store.dispatch(Session.Project.select(second.key));
    });
    expect(await findTreeRow(b.name)).toBeTruthy();
    await waitFor(() => expect(screen.queryByText(a.name)).toBeNull());
  });

  it("should offer to create a visualization in an empty project", async () => {
    await renderFor((await createProject()).key);
    expect(await screen.findByText("No visualizations")).toBeTruthy();
  });

  it("should open the visualization selector from the create action", async () => {
    const { store } = await renderFor((await createProject()).key);
    await waitFor(() => getIconButton(document.body, "add"));
    fireEvent.click(getIconButton(document.body, "add"));
    const tab = await resolveFocusedTab(store, client);
    expect(tab.variant === "view" && tab.type).toBe(Selector.TAB_TYPE);
  });
});
