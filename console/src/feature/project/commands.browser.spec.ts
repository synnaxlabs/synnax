// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, project } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { renderPalette } from "@/feature/command/testutil";
import { Project } from "@/feature/project";
import { expectOffered, findCommand } from "@/platform/command/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { Session } from "@/session";
import {
  captureBrowserDownloads,
  fakePickedFile,
  interceptFilePicker,
  removeSaveFilePicker,
  renderHookWithConsole,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const createProjectWithPanel = async (): Promise<{
  proj: project.Project;
  logName: string;
}> => {
  const proj = await client.projects.create({ name: uniqueName("proj") });
  const logName = uniqueName("log");
  const createdLog = await client.logs.create({ project: proj.key, name: logName });
  await client.panels.create({
    name: "Main",
    root: {
      variant: "leaf",
      tabs: [
        {
          variant: "resource",
          key: uuid.create(),
          resource: log.resourceID(createdLog.key),
        },
      ],
    },
    project: proj.key,
  });
  return { proj, logName };
};

const ZONE_TEXT = "Drop a .zip or folder here";

/** Opens the import modal through the palette, capturing raised statuses. */
const openImportModal = async () => {
  const statuses: Status.NotificationSpec[] = [];
  const { openCommandPalette, selectCommand, store } = await renderPalette({
    commands: Project.COMMANDS,
    client,
    onStatuses: (next) => statuses.splice(0, statuses.length, ...next),
  });
  await openCommandPalette();
  await selectCommand("Import project");
  await screen.findByText(ZONE_TEXT);
  return { statuses, store };
};

describe("Project Commands", () => {
  afterEach(() => {
    removeSaveFilePicker();
    vi.restoreAllMocks();
  });

  it("should open the project creation modal", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Project.COMMANDS,
      client,
    });
    await openCommandPalette();
    await selectCommand("Create project");
    expect(await screen.findByRole("dialog")).toBeTruthy();
  });

  it("should open the import modal when importing a project", async () => {
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Project.COMMANDS,
      client,
    });
    await openCommandPalette();
    await selectCommand("Import project");
    expect(await screen.findByText(ZONE_TEXT)).toBeTruthy();
  });

  it("should import a picked folder with nested group directories", async () => {
    const { statuses, store } = await openImportModal();
    // Installed after the palette click: the interceptor spies every element's click
    // method, which would swallow the palette's synthetic command-select click.
    const picker = interceptFilePicker();
    const name = uniqueName("modal_proj");
    fireEvent.click(screen.getByRole("button", { name: "Select folder" }));
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([
      fakePickedFile(
        "manifest.json",
        JSON.stringify({ version: 1, type: "project", name }),
        `${name}/manifest.json`,
      ),
      fakePickedFile(
        "Pressure.json",
        JSON.stringify({ version: 2, type: "log", name: "Pressure", channels: [] }),
        `${name}/Propulsion/Pressure.json`,
      ),
    ]);
    await waitFor(() =>
      expect(
        statuses.some(
          (st) =>
            st.variant === "success" &&
            st.name === name &&
            st.message === "Imported project",
        ),
      ).toBe(true),
    );
    const imported = Session.Project.selectSelected(store.getState());
    const proj = await client.projects.retrieve(imported);
    expect(proj.name).toEqual(name);
    const groups = await client.groups.retrieve({
      parents: [project.resourceID(imported)],
    });
    expect(groups.map(({ name }) => name)).toEqual(["Propulsion"]);
    const logs = await client.logs.retrieve({ projects: [imported] });
    expect(logs.map(({ name }) => name)).toEqual(["Pressure"]);
    expect(logs[0].group).toEqual(groups[0].key);
  });

  it("should raise an error when the picked folder is not a bundle", async () => {
    const { statuses } = await openImportModal();
    const picker = interceptFilePicker();
    fireEvent.click(screen.getByRole("button", { name: "Select folder" }));
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([fakePickedFile("stray.json", "{}", "no_manifest/stray.json")]);
    await waitFor(() =>
      expect(
        statuses.some(
          (st) => st.variant === "error" && st.message === "Failed to import project",
        ),
      ).toBe(true),
    );
    expect(screen.queryByText(ZONE_TEXT)).not.toBeNull();
  });

  it("should name the file of an Arc whose name is used and stay open", async () => {
    const src = await client.projects.create({ name: uniqueName("modal_proj") });
    const params = {
      name: uniqueName("arc"),
      type: "automation",
      source: { mode: "text" },
    } as const;
    const own = await client.arcs.create({ ...params, project: src.key });
    const { stream } = await client.projects.export(src.key, { encoding: "JSON" });
    const bundle = await new Response(stream).arrayBuffer();
    await client.arcs.delete(own.key);
    await client.arcs.create(params);
    const { statuses } = await openImportModal();
    const picker = interceptFilePicker();
    fireEvent.click(screen.getByText(ZONE_TEXT));
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.selectFiles([new File([bundle], `${src.name}.zip`)]);
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to import project",
          description: expect.stringMatching(
            new RegExp(`\\.json: an Arc named "${params.name}" already exists$`),
          ),
        }),
      ),
    );
    expect(screen.queryByText(ZONE_TEXT)).not.toBeNull();
  });

  it("should export the current project as a zip download", async () => {
    const { proj, logName } = await createProjectWithPanel();
    const downloads = captureBrowserDownloads();
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Project.COMMANDS,
      client,
      preloadedState: {
        [Session.Project.SLICE_NAME]: createActiveState(proj),
      },
    });
    await openCommandPalette();
    await selectCommand("Export current project");
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toBe(`${proj.name}.zip`);
    // Zip entry names are stored uncompressed, so the archive names its own files.
    const archive = new TextDecoder().decode(await downloads.blobs[0].arrayBuffer());
    expect(archive.startsWith("PK")).toBe(true);
    expect(archive).toContain("synnax.json");
    expect(archive).toContain(`/logs/${logName.toLowerCase()}.json`);
    expect(archive).toContain("/panels/main.json");
  });
});

describe("Project Commands permissions", () => {
  it("should offer Create project to an owner", async () => {
    await expectOffered(Project.COMMANDS, "Create project", await roles.get("Owner"));
  });

  it("should offer Import project to an owner", async () => {
    await expectOffered(Project.COMMANDS, "Import project", await roles.get("Owner"));
  });

  it("should withhold Create project from a viewer", async () => {
    const gate = findCommand(Project.COMMANDS, "Create project").useVisible;
    assertDefined(gate);
    const read = findCommand(Project.COMMANDS, "Export current project").useVisible;
    assertDefined(read);
    const { result } = await renderHookWithConsole(
      () => ({ visible: gate(), readable: read() }),
      { client: await roles.get("Viewer") },
    );
    await waitFor(() => expect(result.current.readable).toBe(true));
    expect(result.current.visible).toBe(false);
  });

  it("should withhold Import project from a viewer", async () => {
    const gate = findCommand(Project.COMMANDS, "Import project").useVisible;
    assertDefined(gate);
    const read = findCommand(Project.COMMANDS, "Export current project").useVisible;
    assertDefined(read);
    const { result } = await renderHookWithConsole(
      () => ({ visible: gate(), readable: read() }),
      { client: await roles.get("Viewer") },
    );
    await waitFor(() => expect(result.current.readable).toBe(true));
    expect(result.current.visible).toBe(false);
  });

  it("should still offer Export current project to a viewer", async () => {
    await expectOffered(
      Project.COMMANDS,
      "Export current project",
      await roles.get("Viewer"),
    );
  });

  it("should withhold Open sample project outside Synnax Desktop", async () => {
    const gate = findCommand(Project.COMMANDS, "Open sample project").useVisible;
    assertDefined(gate);
    const create = findCommand(Project.COMMANDS, "Create project").useVisible;
    assertDefined(create);
    const { result } = await renderHookWithConsole(
      () => ({ visible: gate(), creatable: create() }),
      { client: await roles.get("Owner") },
    );
    await waitFor(() => expect(result.current.creatable).toBe(true));
    expect(result.current.visible).toBe(false);
  });
});
