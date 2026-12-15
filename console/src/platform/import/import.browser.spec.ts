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
  log,
  type project,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { REQUEST_SIZE_LIMIT } from "@synnaxlabs/freighter";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { findImportDialog, pickFiles, waitForImport } from "@/platform/import/testutil";
import { findLastButton } from "@/platform/modals/testutil";

const client = createTestClient();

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

const findGroupOf = async (title: string): Promise<HTMLElement> =>
  await screen.findByRole("region", { name: title });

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
        (await client.logs.retrieve({ projects: [proj.key] })).map(({ name }) => name),
      ).toEqual([original.name, original.name]),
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
    screen.getByText("Imports the file.");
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
    fireEvent.click(findLastButton("Import"));
    await waitFor(async () => expect(await logChannelsIn(proj)).toEqual([[]]));
  });

  it("should list a key with no channel and import without it", async () => {
    const proj = await createProject();
    const folder = await createFolder();
    const ch = await createChannel(folder);
    const gone = await createDeletedKey(folder);
    await pickFiles(client, proj, [
      { name: "Keys.json", text: logFile([ch.key, gone]) },
    ]);
    await findImportDialog("Keys.json");
    const missing = await findGroupOf("Key with no channel");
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
    await pickFiles(client, proj, [{ name: "Large.json", text }]);
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Failed to import Large.json");
    within(dialog).getByText("The file is larger than the Core takes.");
    expect(dialog.textContent).not.toContain("[freighter]");
    expect(within(dialog).queryByRole("button", { name: /Try again/ })).toBeNull();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await logChannelsIn(proj)).toEqual([]);
  });

  it("should show why the plan failed for a path that names no channel", async () => {
    const proj = await createProject();
    const path = `${uniqueName("folder")}.${uniqueName("ch")}`;
    await pickFiles(client, proj, [{ name: "Missing.json", text: logFile([path]) }]);
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Failed to import Missing.json");
    expect(dialog.textContent).toContain(`no channel is at "${path}"`);
    // The file names no key, and pressing Try again fails the same way.
    expect(dialog.textContent).not.toContain("by key");
    expect(within(dialog).queryByRole("button", { name: /Try again/ })).toBeNull();
    fireEvent.click(findLastButton("Cancel"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await logChannelsIn(proj)).toEqual([]);
  });
});
