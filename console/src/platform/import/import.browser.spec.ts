// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  type group,
  imex,
  impact,
  log,
  type panel,
  project,
  schematic,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { REQUEST_SIZE_LIMIT } from "@synnaxlabs/freighter";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Import } from "@/platform/import";
import { findImportDialog, pickFiles, waitForImport } from "@/platform/import/testutil";
import {
  findLastButton,
  findModalWithText,
  pressEscape,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { createActiveState } from "@/platform/project/testutil";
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

/** Returns the key of a channel that the Core deleted, which no live channel holds. */
const createDeletedKey = async (folder: group.Group): Promise<channel.Key> => {
  const { key } = await createChannel(folder);
  const change = impact.deleteChannels([key]);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
  return key;
};

const pathOf = (folder: group.Group, ch: channel.Channel): string =>
  `${folder.name}.${ch.name}`;

/** Returns the text of a log file whose entries link links, raw keys or paths. */
const logFile = (links: (channel.Key | string)[]): string =>
  JSON.stringify({
    version: 2,
    type: "log",
    name: uniqueName("log"),
    channels: links.map((link) => ({ channel: link })),
  });

/** Returns the channels of each log in proj. */
const logChannelsIn = async (proj: project.Project): Promise<channel.Key[][]> =>
  (await client.logs.retrieve({ projects: [proj.key] })).map(({ channels }) =>
    channels.map(({ channel }) => channel),
  );

/**
 * Makes each plan of client move key to path, or to a channel that it does not name. A
 * Core plans this only for a time channel that the update to v0.63 removed.
 */
const planMoveOf = (key: channel.Key, path?: string): void => {
  const plan = client.impact.plan.bind(client.impact);
  const spy = vi.spyOn(client.impact, "plan").mockImplementation(async (...args) => {
    const result = await plan(...args);
    return {
      ...result,
      entries: result.entries.map((e) =>
        e.record.key === String(key) ? { ...e, effect: "retarget", path } : e,
      ),
    };
  });
  onTestFinished(() => spy.mockRestore());
};

const findGroupOf = async (title: string): Promise<HTMLElement> =>
  await screen.findByRole("region", { name: title });

/**
 * Returns the text of a schematic file of about size bytes, as an export of a schematic
 * with many text boxes writes it, under the name name.
 */
const largeSchematicFile = async (
  proj: project.Project,
  name: string,
  size: number,
): Promise<string> => {
  const one = await client.schematics.create({
    project: proj.key,
    name: uniqueName("template"),
    nodes: [
      {
        key: "node-0",
        position: { x: 0, y: 0 },
        config: { variant: "text_box", value: "PT-101 discharge pressure" },
      },
    ],
  });
  const stream = await client.imex.export(schematic.resourceID(one.key), {
    encoding: "JSON",
  });
  const exported = JSON.parse(await new Response(stream).text()) as {
    name: string;
    nodes: { key: string; position: { x: number; y: number } }[];
  };
  const [node] = exported.nodes;
  const withNodes = (count: number): string =>
    JSON.stringify(
      {
        ...exported,
        name,
        nodes: Array.from({ length: count }, (_, i) => ({
          ...node,
          key: `node-${i}`,
          position: { x: (i % 100) * 150, y: Math.floor(i / 100) * 60 },
        })),
      },
      null,
      2,
    );
  const base = withNodes(1).length;
  const perNode = withNodes(2).length - base;
  return withNodes(1 + Math.floor((size - base) / perNode));
};

/** Deletes the channel with key through the other Console. */
const deleteChannel = async (key: channel.Key): Promise<void> => {
  const change = impact.deleteChannels([key]);
  const { token } = await other.impact.plan(change);
  await other.impact.apply(change, { token });
};

/** Picks files through the import of proj, and returns the Console store. */
const pickFilesWithStore = async (
  proj: project.Project,
  files: { name: string; text: string }[],
): Promise<TestStore> => {
  const picker = interceptFilePicker();
  const { store } = await renderModalOpener(Import.use, [proj.key], {
    client,
    preloadedState: { project: createActiveState(proj) },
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

/**
 * Picks a file that links two channels into a new project, and checks Remove all in its
 * change dialog. Returns the project and the first channel.
 */
const pickAndRemoveAll = async (): Promise<{
  proj: project.Project;
  a: channel.Channel;
}> => {
  const proj = await createProject();
  const folder = await createFolder();
  const a = await createChannel(folder);
  const b = await createChannel(folder);
  await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([a.key, b.key]) }]);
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
  return { proj, a };
};

describe("import through the change dialog", () => {
  it("should import an exported file with no dialog", async () => {
    const proj = await createProject();
    const original = await client.logs.create({
      project: proj.key,
      name: uniqueName("log"),
    });
    const stream = await client.imex.export(log.resourceID(original.key), {
      encoding: "JSON",
    });
    const text = await new Response(stream).text();
    await pickFiles(client, proj, [{ name: "Exported.json", text }]);
    await waitFor(async () =>
      expect(
        (await client.logs.retrieve({ projects: [proj.key] }))
          .map(({ name }) => name)
          .toSorted(),
      ).toEqual([original.name, `${original.name} (1)`]),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should import a file that names each channel by path with no dialog", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "Paths.json", text: logFile([pathOf(folder, ch)]) },
    ]);
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should say what the import does while an import with no dialog is slow", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const { promise: held, resolve: release } = Promise.withResolvers<void>();
    const apply = client.impact.apply.bind(client.impact);
    const slow = vi
      .spyOn(client.impact, "apply")
      .mockImplementation(async (...args) => {
        await held;
        return await apply(...args);
      });
    onTestFinished(() => slow.mockRestore());
    await pickFiles(client, proj, [
      { name: "Paths.json", text: logFile([pathOf(folder, ch)]) },
    ]);
    await screen.findByRole("heading", { name: "Import Paths.json" });
    // The dialog can open before the plan loads, and shows another text until then.
    await screen.findByText("Imports the file.");
    release();
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]));
  });

  it("should show the channel that a key links to, and import the link", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([ch.key]) }]);
    await findImportDialog("Keys.json");
    const linked = await findGroupOf("Channel linked by key");
    expect(linked.textContent).toContain(pathOf(folder, ch));
    expect(within(linked).getByRole("checkbox")).not.toBeChecked();
    screen.getByText(
      "The file names the channel by key. On this Core, the key can name a different " +
        'channel. Check "Remove" to import without the channel.',
    );
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should keep the file name in the title after the Core refuses a stale plan", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([ch.key]) }]);
    await findImportDialog("Keys.json");
    const rename = impact.renameChannel(ch.key, uniqueName("ch"));
    const { token } = await client.impact.plan(rename);
    await client.impact.apply(rename, { token });
    fireEvent.click(findLastButton("Import"));
    await screen.findByText("These records changed. Check them again.");
    await findImportDialog("Keys.json");
  });

  it("should import without a channel that the user checks Remove on", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const kept = await createChannel(folder);
    const dropped = await createChannel(folder);
    const statuses = await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([kept.key, dropped.key]) },
    ]);
    await findImportDialog("Keys.json");
    const linked = await findGroupOf("Channels linked by key");
    const remove = `${pathOf(folder, dropped)} Remove`;
    fireEvent.click(within(linked).getByRole("checkbox", { name: remove }));
    await waitFor(() =>
      expect(within(linked).getByRole("checkbox", { name: remove })).toBeChecked(),
    );
    await waitForImport();
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[kept.key]]));
    // The dialog adds each status before it closes. A channel's drop updates no task.
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(statuses()).not.toContainEqual(
      expect.objectContaining({ message: "Updated task" }),
    );
  });

  it("should remove every channel with Remove all", async () => {
    const { proj } = await pickAndRemoveAll();
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[]]));
  });

  it("should list a key with no channel and import without it", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const gone = await createDeletedKey(folder);
    const retrieve = vi.spyOn(client.resources, "retrieve");
    onTestFinished(() => retrieve.mockRestore());
    await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([ch.key, gone]) },
    ]);
    await findImportDialog("Keys.json");
    const missing = await findGroupOf("Key with no channel");
    expect(retrieve).not.toHaveBeenCalledWith(
      expect.arrayContaining([channel.resourceID(gone)]),
    );
    // A list of keys shows each digit at one width, so the keys line up.
    const key = within(missing).getByText(String(gone));
    expect(getComputedStyle(key).fontVariantNumeric).toBe("tabular-nums");
    expect(within(missing).queryByRole("checkbox")).toBeNull();
    screen.getByText(
      "No channel on this Core has the key, so the import leaves it out.",
    );
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[ch.key]]));
  });

  it("should show the channel that replaces a removed time channel", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const moved = await createDeletedKey(folder);
    planMoveOf(moved, "Tank.daq_time");
    await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([moved]) }]);
    await findImportDialog("Keys.json");
    const replaced = await findGroupOf("Time channel with a replacement");
    expect(replaced.textContent).toContain("Tank.daq_time");
    expect(replaced.textContent).not.toContain(String(moved));
    expect(within(replaced).queryByRole("checkbox")).toBeNull();
    within(replaced).getByText(
      "The update to v0.63 removed the time channel that the file names. The import " +
        "uses this channel in its place.",
    );
  });

  it("should show the key of a removed time channel when the plan names no replacement", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const moved = await createDeletedKey(folder);
    planMoveOf(moved);
    await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([moved]) }]);
    await findImportDialog("Keys.json");
    const replaced = await findGroupOf("Time channel with a replacement");
    within(replaced).getByText(String(moved));
    within(replaced).getByText(
      "The update to v0.63 removed the time channel with this key. The import chooses " +
        "what to use in its place.",
    );
  });

  it("should import nothing when the user cancels", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [{ name: "Keys.json", text: logFile([ch.key]) }]);
    await findImportDialog("Keys.json");
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await logChannelsIn(proj)).toEqual([]);
  });

  it("should show the dialog of each file after the one before it closes", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    await pickFiles(client, proj, [
      { name: "First.json", text: logFile([ch.key]) },
      { name: "Second.json", text: logFile([ch.key]) },
    ]);
    await findImportDialog("First.json");
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    fireEvent.click(findLastButton("Import"));
    await findImportDialog("Second.json");
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () =>
      expect(await logChannelsIn(proj)).toEqual([[ch.key], [ch.key]]),
    );
  });

  it("should say that a file is larger than the Core takes, with no Try again", async () => {
    const proj = await createProject();
    const text = `${" ".repeat(REQUEST_SIZE_LIMIT)}${logFile([])}`;
    const stream = vi.spyOn(File.prototype, "stream");
    onTestFinished(() => stream.mockRestore());
    await pickFiles(client, proj, [{ name: "Large.json", text }]);
    const dialog = await findModalWithText("Failed to import Large.json");
    within(dialog).getByText("The file is larger than the Core takes.");
    expect(stream).not.toHaveBeenCalled();
    expect(dialog.textContent).not.toContain("[freighter]");
    expect(within(dialog).queryByText(/Try again/)).toBeNull();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { hidden: true })).toBeNull(),
    );
    expect(await logChannelsIn(proj)).toEqual([]);
  });

  it(
    "should import a schematic file that the import route takes",
    { timeout: 60_000 },
    async () => {
      const control = await createProject();
      const proj = await createProject();
      const name = uniqueName("large");
      const text = await largeSchematicFile(control, name, 3_900_000);
      const bytes = new TextEncoder().encode(text);
      // The file is under the Core's request limit, so the import route that the
      // Console used before takes it as it is.
      expect(bytes.byteLength).toBeLessThan(REQUEST_SIZE_LIMIT);
      await client.imex.import(bytes, {
        ...imex.JSON_OPTIONS,
        filename: "Large.json",
        parent: project.resourceID(control.key),
      });
      expect(
        (await client.schematics.retrieve({ projects: [control.key] })).filter(
          (s) => s.name === name,
        ),
      ).toHaveLength(1);
      // The file names no channel, so the Console imports it with no question.
      await pickFiles(client, proj, [{ name: "Large.json", text }]);
      await waitFor(
        async () => {
          const dialog = screen.queryByRole("dialog");
          expect(dialog?.textContent ?? "").not.toContain("Failed");
          expect(
            (await client.schematics.retrieve({ projects: [proj.key] })).map(
              (s) => s.name,
            ),
          ).toEqual([name]);
        },
        { timeout: 30_000 },
      );
    },
  );

  it("should show why the plan failed for a path that names no channel", async () => {
    const proj = await createProject();
    const path = `${uniqueName("folder")}.${uniqueName("ch")}`;
    await pickFiles(client, proj, [{ name: "Missing.json", text: logFile([path]) }]);
    const dialog = await findModalWithText("Failed to import Missing.json");
    const error = await within(dialog).findByRole("alert");
    expect(error.textContent).toContain("Failed to import Missing.json");
    expect(error.textContent).toContain(`no channel is at "${path}"`);
    expect(error.parentElement).toContainElement(findLastButton("Cancel"));
    // The dialog has no list to check.
    expect(dialog.textContent).not.toContain("Check the channels below");
    // The file names no key, and pressing Try again fails the same way.
    expect(dialog.textContent).not.toContain("by key");
    expect(within(dialog).queryByText(/Try again/)).toBeNull();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { hidden: true })).toBeNull(),
    );
    expect(await logChannelsIn(proj)).toEqual([]);
  });
});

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
    const { proj, a } = await pickAndRemoveAll();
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
