// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type group, impact } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice } from "@/feature/ni/task/testutil";
import { findImportDialog, pickFiles } from "@/platform/import/testutil";
import { findLastButton } from "@/platform/modals/testutil";

const client = createTestClient();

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

/**
 * Returns the text of a digital write task file, as a stable Core wrote it before
 * channel paths, whose one channel links cmd and state by key.
 */
const taskFile = (
  name: string,
  device: string,
  cmd: channel.Key,
  state: channel.Key,
): string =>
  JSON.stringify({
    version: 2,
    type: NI.Task.DIGITAL_WRITE_TYPE,
    name,
    device,
    state_rate: 10,
    auto_start: false,
    data_saving_disabled: false,
    channels: [
      {
        key: "ch-do-0",
        port: 0,
        line: 0,
        disabled: false,
        cmd_channel: cmd,
        state_channel: state,
        cmd_channel_name: uniqueName("cmd"),
        state_channel_name: uniqueName("state"),
      },
    ],
  });

describe("import of an NI task file", () => {
  it("should keep each live link of the task, and its slot of a key with no channel", async () => {
    const proj = await client.projects.create({ name: uniqueName("project") });
    const folder = await client.groups.create({
      scope: "channel",
      name: uniqueName("folder"),
    });
    const cmd = await createChannel(folder);
    const gone = await createDeletedKey(folder);
    const dev = await createNIDevice(client);
    const name = uniqueName("task");
    await pickFiles(client, proj, [
      { name: "Task.json", text: taskFile(name, dev.key, cmd.key, gone) },
    ]);
    await findImportDialog("Task.json");
    const linked = await screen.findByRole("region", { name: "Channel linked by key" });
    expect(linked.textContent).toContain(`${folder.handle}.${cmd.handle}`);
    expect(within(linked).queryByRole("checkbox")).toBeNull();
    within(linked).getByText(
      "The file names the channel by key. On this Core, the key can name a different " +
        "channel. The task keeps the channel. To change it, edit the task after the " +
        "import.",
    );
    const missing = await screen.findByRole("region", { name: "Key with no channel" });
    expect(missing.textContent).toContain(String(gone));
    screen.getByText(
      "No channel on this Core has the key, so the task keeps its slot with no channel.",
    );
    fireEvent.click(findLastButton("Import"));
    const imported = await waitFor(async () => {
      const [found] = await client.tasks.retrieve({
        searchTerm: name,
        schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      });
      expect(found?.name).toBe(name);
      return found;
    });
    expect(imported.config.channels[0].cmdChannel).toBe(cmd.key);
    expect(imported.config.channels[0].stateChannel).toBe(0);
  });
});
