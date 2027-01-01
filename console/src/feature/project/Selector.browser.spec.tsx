// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type project, type Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Project } from "@/feature/project";
import { Modals } from "@/platform/modals";
import { createActiveState } from "@/platform/project/testutil";
import { Tree } from "@/platform/tree";
import { findModalButton } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  awaitTextEditingElement,
  captureBrowserDownloads,
  commitTextEdit,
  createConsoleWrapper,
  getBySelector,
  pickOption,
  renderWithConsole,
  resolveFocusedTab,
} from "@/testutil";

const client: Synnax = createTestClient();

const roles = new RoleClients(client);

const TRIGGER = ".console-project-selector__trigger";

/**
 * The selector as the Console mounts it: under the project guard, in the tree provider
 * that its project menu reads, beside the modal stack.
 */
const SELECTOR = (
  <Tree.Provider items={{}}>
    <Project.Guard>
      <Project.Selector />
    </Project.Guard>
    <Modals.Stack />
  </Tree.Provider>
);

interface OpenSelectorOptions {
  /** The client that renders the selector. */
  as?: Synnax;
  /** Whether the project that `term` matches is the open project. */
  open?: boolean;
}

/** Opens the selector dialog with a freshly created project matched by `term`. */
const openSelectorAt = async (
  term: string,
  { as = client, open = false }: OpenSelectorOptions = {},
) => {
  const target = await client.projects.create({ name: term });
  const active = open
    ? target
    : await client.projects.create({ name: `proj-active-${id.create()}` });
  const { wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(active) },
  });
  const { container } = render(SELECTOR, { wrapper });
  fireEvent.click(await waitFor(() => getBySelector(container, TRIGGER)));
  const search = await screen.findByPlaceholderText("Search projects...");
  fireEvent.change(search, { target: { value: term } });
  await screen.findByText(term);
  return { active, target, store };
};

afterEach(() => {
  vi.restoreAllMocks();
});

describe("Project.Selector", () => {
  it("renders nothing when the user lacks retrieve permission", async () => {
    const { container } = await renderWithConsole(<Project.Selector />, {
      preloadedState: {
        [Session.Project.SLICE_NAME]: {
          ...Session.Project.ZERO_SLICE_STATE,
          selected: id.create(),
        },
      },
    });
    expect(container.querySelector(TRIGGER)).toBeNull();
  });

  it("switches the active project on selection", async () => {
    const active: project.Project = await client.projects.create({
      name: `proj-active-${id.create()}`,
    });
    const target: project.Project = await client.projects.create({
      name: `proj-target-${id.create()}`,
    });
    const { wrapper, store } = await createConsoleWrapper({
      client,
      preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(active) },
    });
    const { container } = render(SELECTOR, { wrapper });

    const trigger = await waitFor(() => getBySelector(container, TRIGGER));
    fireEvent.click(trigger);
    await pickOption(target.name, "Search projects...");

    await waitFor(() =>
      expect(Session.Project.selectSelected(store.getState())).toBe(target.key),
    );
  });

  it("names its dialog and its list", async () => {
    await openSelectorAt(`proj-named-${id.create()}`);
    expect(screen.getByRole("dialog", { name: "Projects" })).toBeTruthy();
    expect(screen.getByRole("listbox", { name: "Projects" })).toBeTruthy();
  });

  it("gives numbered siblings different avatar initials", async () => {
    const active: project.Project = await client.projects.create({
      name: `proj-active-${id.create()}`,
    });
    const prefix = uniqueName("stand");
    await client.projects.create({ name: `${prefix}_1` });
    await client.projects.create({ name: `${prefix}_2` });
    const { wrapper } = await createConsoleWrapper({
      client,
      preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(active) },
    });
    const { container } = render(SELECTOR, { wrapper });

    const trigger = await waitFor(() => getBySelector(container, TRIGGER));
    fireEvent.click(trigger);
    const search = await screen.findByPlaceholderText("Search projects...");
    fireEvent.change(search, { target: { value: prefix } });
    await screen.findByText(`${prefix}_1`);

    expect(await screen.findByText("S1")).toBeTruthy();
    expect(await screen.findByText("S2")).toBeTruthy();
  });

  it("renames a project in place from the context menu", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"));
    fireEvent.contextMenu(await screen.findByText(target.name));
    fireEvent.click(await screen.findByText("Rename"));
    const editor = await awaitTextEditingElement();
    const renamed = uniqueName("renamed");
    commitTextEdit(editor, renamed);
    await waitFor(async () =>
      expect((await client.projects.retrieve(target.key)).name).toBe(renamed),
    );
  });

  it("does not start an edit when the project name is double-clicked", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"));
    const name = await screen.findByText(target.name);
    fireEvent.doubleClick(name);
    await act(async () => {});
    expect(name.getAttribute("contenteditable")).not.toBe("true");
  });

  it("offers the create, import, export, and link actions on the open project", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"), { open: true });
    fireEvent.contextMenu(await screen.findByText(target.name));
    expect(await screen.findByText("Rename")).toBeTruthy();
    for (const item of [
      "Change handle",
      "Create line plot",
      "Create log",
      "Create table",
      "Create schematic",
      "Create video",
      "Import components",
      "Export",
      "Copy link",
      "Delete",
      "Reload Console",
    ])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("leaves out the create items on a project that is not open", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"));
    fireEvent.contextMenu(await screen.findByText(target.name));
    expect(await screen.findByText("Import components")).toBeTruthy();
    expect(screen.getByText("Export")).toBeTruthy();
    expect(screen.getByText("Delete")).toBeTruthy();
    for (const item of [
      "Create line plot",
      "Create log",
      "Create table",
      "Create schematic",
      "Create video",
    ])
      expect(screen.queryByText(item)).toBeNull();
  });

  it("creates a log inside the open project from its menu", async () => {
    const { target, store } = await openSelectorAt(uniqueName("proj"), { open: true });
    fireEvent.contextMenu(await screen.findByText(target.name));
    fireEvent.click(await screen.findByText("Create log"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
    const created = await client.logs.retrieve(tab.resource.key);
    expect(created.name).toBe("Log");
    expect(created.project).toBe(target.key);
  });

  it("exports the clicked project rather than the open one", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"));
    const logName = uniqueName("log");
    await client.logs.create({ project: target.key, name: logName });
    const downloads = captureBrowserDownloads();
    fireEvent.contextMenu(await screen.findByText(target.name));
    fireEvent.click(await screen.findByText("Export"));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    // The zip takes the clicked project's name and carries its members.
    expect(downloads.anchors[0].download).toBe(`${target.name}.zip`);
    const archive = new TextDecoder().decode(await downloads.blobs[0].arrayBuffer());
    expect(archive).toContain(`${logName.toLowerCase()}.json`);
  });

  it("closes the open project when it is deleted", async () => {
    const { target, store } = await openSelectorAt(uniqueName("proj"), { open: true });
    fireEvent.contextMenu(await screen.findByText(target.name));
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${target.name}?`);
    fireEvent.click(findModalButton("Delete"));
    await waitFor(() =>
      expect(Session.Project.selectOptionalSelected(store.getState())).toBeUndefined(),
    );
    await waitFor(async () => {
      await expect(client.projects.retrieve(target.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  it("offers a menu when the create row is right-clicked", async () => {
    await openSelectorAt(uniqueName("proj"));
    fireEvent.contextMenu(await screen.findByText("Create project"));
    expect(await screen.findByText("Reload Console")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
  });

  it("withholds rename, the create actions, and delete from a viewer", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"), {
      as: await roles.get("Viewer"),
      open: true,
    });
    fireEvent.contextMenu(await screen.findByText(target.name));
    expect(await screen.findByText("Copy as JSON")).toBeTruthy();
    await act(async () => {});
    for (const item of [
      "Rename",
      "Change handle",
      "Create line plot",
      "Create schematic",
      "Import components",
      "Delete",
    ])
      expect(screen.queryByText(item)).toBeNull();
  });

  it("renders the project name as plain text for a viewer", async () => {
    const { target } = await openSelectorAt(uniqueName("proj"), {
      as: await roles.get("Viewer"),
    });
    const name = await screen.findByText(target.name);
    await act(async () => {});
    expect(name.className).not.toContain("lyra-text--editable");
  });
});
