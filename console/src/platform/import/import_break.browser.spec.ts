// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  type group,
  impact,
  type panel,
  type project,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Import } from "@/platform/import";
import { findImportDialog, pickFiles, waitForImport } from "@/platform/import/testutil";
import {
  findLastButton,
  pressEscape,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { Session } from "@/session";
import { fakePickedFile, interceptFilePicker, type TestStore } from "@/testutil";

const client = createTestClient();
// A second Console that changes the same channels while the first one imports.
const other = createTestClient();

const createProject = async (): Promise<project.Project> =>
  await client.projects.create({ name: uniqueName("project") });

const createFolder = async (): Promise<group.Group> =>
  await client.groups.create({ scope: "channel", name: uniqueName("folder") });

const createChannel = async (folder: group.Group): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });

/** Deletes the channel with key through the other Console. */
const deleteChannel = async (key: channel.Key): Promise<void> => {
  const change = impact.deleteChannels([key]);
  const { token } = await other.impact.plan(change);
  await other.impact.apply(change, { token });
};

const pathOf = (folder: group.Group, ch: channel.Channel): string =>
  `${folder.name}.${ch.name}`;

const logFile = (links: (channel.Key | string)[]): string =>
  JSON.stringify({
    version: 2,
    type: "log",
    name: uniqueName("log"),
    channels: links.map((link) => ({ channel: link })),
  });

const logChannelsIn = async (proj: project.Project): Promise<channel.Key[][]> =>
  (await client.logs.retrieve({ projects: [proj.key] })).map(({ channels }) =>
    channels.map(({ channel }) => channel),
  );

const findGroupOf = async (title: string): Promise<HTMLElement> =>
  await screen.findByRole("region", { name: title });

/** Picks files through the import of proj, and returns the Console store. */
const pickFilesWithStore = async (
  proj: project.Project,
  files: { name: string; text: string }[],
): Promise<TestStore> => {
  const picker = interceptFilePicker();
  const { store } = await renderModalOpener(Import.use, [proj.key], {
    client,
    preloadedState: { project: { version: 0, selected: proj.key } },
  });
  await waitFor(() => expect(picker.lastInput()).toBeDefined());
  picker.selectFiles(files.map(({ name, text }) => fakePickedFile(name, text)));
  return store;
};

const awaitPanel = async (store: TestStore): Promise<panel.Key> =>
  await waitFor(
    () => {
      const selected = Session.Panel.selectSelected(store.getState());
      if (selected == null) throw new Error("no panel opened for the batch");
      return selected;
    },
    { timeout: 5000 },
  );

const tabKeys = async (panelKey: panel.Key): Promise<string[]> => {
  const { root } = await client.panels.retrieve(panelKey);
  if (root.variant !== "leaf") throw new Error("expected a leaf");
  return root.tabs.map((tab) => {
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    return tab.resource.key;
  });
};

describe("import through the change dialog, under faults", () => {
  it("should import once a channel checked for Remove is deleted by another Console", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const kept = await createChannel(folder);
    const removed = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([kept.key, removed.key]) },
    ]);
    await findImportDialog("Keys.json");
    const linked = await findGroupOf("Channels linked by key");
    const remove = `${pathOf(folder, removed)} Remove`;
    fireEvent.click(within(linked).getByRole("checkbox", { name: remove }));
    await waitFor(() =>
      expect(within(linked).getByRole("checkbox", { name: remove })).toBeChecked(),
    );
    await waitForImport();
    await deleteChannel(removed.key);
    fireEvent.click(findLastButton("Import"));
    const dialog = screen.getByRole("dialog");
    // The Core either refuses the stale plan, so the dialog lists the channel again,
    // or it imports without the channel that the user removed.
    await waitFor(
      async () => {
        const text = dialog.isConnected ? dialog.textContent : "";
        expect(text).not.toContain("cannot take drop");
        if (!dialog.isConnected)
          expect(await logChannelsIn(proj)).toEqual([[kept.key]]);
        else expect(text).toContain("These records changed. Check them again.");
      },
      { timeout: 5000 },
    );
  });

  it("should keep Import open when a channel checked for Remove is deleted before the next check", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const a = await createChannel(folder);
    const b = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([a.key, b.key]) },
    ]);
    await findImportDialog("Keys.json");
    const linked = await findGroupOf("Channels linked by key");
    const removeA = `${pathOf(folder, a)} Remove`;
    const removeB = `${pathOf(folder, b)} Remove`;
    fireEvent.click(within(linked).getByRole("checkbox", { name: removeA }));
    await waitFor(() =>
      expect(within(linked).getByRole("checkbox", { name: removeA })).toBeChecked(),
    );
    await waitForImport();
    await deleteChannel(a.key);
    fireEvent.click(within(linked).getByRole("checkbox", { name: removeB }));
    const dialog = screen.getByRole("dialog");
    await waitFor(
      () => {
        expect(dialog.textContent).not.toContain("cannot take drop");
        expect(findLastButton("Import").getAttribute("aria-disabled")).toBeNull();
      },
      { timeout: 5000 },
    );
  });

  it("should import a file named by path when the user clicks the page while it plans", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const { promise: held, resolve: release } = Promise.withResolvers<void>();
    const plan = client.impact.plan.bind(client.impact);
    const slow = vi.spyOn(client.impact, "plan").mockImplementation(async (...args) => {
      await held;
      return await plan(...args);
    });
    onTestFinished(() => slow.mockRestore());
    await pickFiles(client, proj, [
      { name: "Paths.json", text: logFile([pathOf(folder, ch)]) },
    ]);
    await waitFor(() => expect(slow).toHaveBeenCalled());
    // The user clicks the Console, which shows no dialog for this file.
    fireEvent.pointerDown(document.body);
    release();
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]), {
      timeout: 5000,
    });
  });

  it("should import the second file after Escape on the first", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "First.json", text: logFile([ch.key]) },
      { name: "Second.json", text: logFile([ch.key]) },
    ]);
    await findImportDialog("First.json");
    await pressEscape();
    await findImportDialog("Second.json");
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]), {
      timeout: 5000,
    });
  });

  it("should open the tabs of the files around one whose plan fails", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const missing = `${uniqueName("folder")}.${uniqueName("ch")}`;
    const store = await pickFilesWithStore(proj, [
      { name: "First.json", text: logFile([ch.key]) },
      { name: "Missing.json", text: logFile([missing]) },
      { name: "Third.json", text: logFile([ch.key]) },
    ]);
    await findImportDialog("First.json");
    fireEvent.click(findLastButton("Import"));
    const failed = await screen.findByRole("heading", { name: "Import Missing.json" });
    await within(failed.closest("dialog") as HTMLElement).findByText(
      "Failed to import Missing.json",
    );
    fireEvent.click(findLastButton("Cancel"));
    await findImportDialog("Third.json");
    fireEvent.click(findLastButton("Import"));
    const panelKey = await awaitPanel(store);
    await waitFor(
      async () => {
        const logs = await client.logs.retrieve({ projects: [proj.key] });
        expect(logs).toHaveLength(2);
        expect((await tabKeys(panelKey)).toSorted()).toEqual(
          logs.map(({ key }) => key).toSorted(),
        );
      },
      { timeout: 5000 },
    );
  });

  it("should keep Remove all after another Console renames a channel", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const a = await createChannel(folder);
    const b = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([a.key, b.key]) },
    ]);
    await findImportDialog("Keys.json");
    const linked = await findGroupOf("Channels linked by key");
    fireEvent.click(within(linked).getByRole("checkbox", { name: "Remove all" }));
    await waitFor(() =>
      expect(
        within(linked)
          .getAllByRole("checkbox")
          .filter((box) => !(box as HTMLInputElement).checked),
      ).toHaveLength(0),
    );
    await waitForImport();
    const rename = impact.renameChannel(a.key, uniqueName("ch"));
    const { token } = await other.impact.plan(rename);
    await other.impact.apply(rename, { token });
    fireEvent.click(findLastButton("Import"));
    await screen.findByText("These records changed. Check them again.");
    await findImportDialog("Keys.json");
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[]]), {
      timeout: 5000,
    });
  });

  it("should import two files that name the same key, each with its own pick", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const a = await createChannel(folder);
    const b = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "First.json", text: logFile([a.key, b.key]) },
      { name: "Second.json", text: logFile([a.key, b.key]) },
    ]);
    await findImportDialog("First.json");
    const linked = await findGroupOf("Channels linked by key");
    const removeA = `${pathOf(folder, a)} Remove`;
    fireEvent.click(within(linked).getByRole("checkbox", { name: removeA }));
    await waitFor(() =>
      expect(within(linked).getByRole("checkbox", { name: removeA })).toBeChecked(),
    );
    await waitForImport();
    fireEvent.click(findLastButton("Import"));
    await findImportDialog("Second.json");
    const second = await findGroupOf("Channels linked by key");
    // The second dialog starts with no pick of the first.
    expect(
      within(second)
        .getAllByRole("checkbox")
        .filter((box) => (box as HTMLInputElement).checked),
    ).toHaveLength(0);
    fireEvent.click(findLastButton("Import"));
    await waitFor(
      async () =>
        expect((await logChannelsIn(proj)).map((keys) => keys.toSorted())).toEqual(
          expect.arrayContaining([[b.key], [a.key, b.key].toSorted()]),
        ),
      { timeout: 5000 },
    );
  });
});
