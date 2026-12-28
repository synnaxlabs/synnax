// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  color,
  framer,
  group,
  label,
  project,
  ranger,
  type resource,
  retention,
  status,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  failRequests,
  type TestPolicy,
} from "@synnaxlabs/client/testutil";
import { Size, TimeSpan } from "@synnaxlabs/x";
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
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Disk } from "@/feature/disk";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { createTestSavedData } from "@/platform/saved-data/testutil";
import {
  createConsoleWrapper,
  getBySelector,
  openContextMenu,
  queryIcon,
  readMenuLabels,
  resizePage,
} from "@/testutil";

const client = createTestClient();

const READS = [
  access.policy.TYPE_RESOURCE_ID,
  access.role.TYPE_RESOURCE_ID,
  user.TYPE_RESOURCE_ID,
  color.TYPE_RESOURCE_ID,
  channel.TYPE_RESOURCE_ID,
  group.TYPE_RESOURCE_ID,
  label.TYPE_RESOURCE_ID,
  project.TYPE_RESOURCE_ID,
  ranger.TYPE_RESOURCE_ID,
  retention.TYPE_RESOURCE_ID,
  status.TYPE_RESOURCE_ID,
];

const EDITS: TestPolicy[] = [
  { name: "create", objects: [retention.TYPE_RESOURCE_ID], actions: ["create"] },
  {
    name: "update",
    objects: [
      channel.TYPE_RESOURCE_ID,
      group.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
      retention.TYPE_RESOURCE_ID,
    ],
    actions: ["update"],
  },
  {
    name: "delete",
    objects: [framer.TYPE_RESOURCE_ID, retention.TYPE_RESOURCE_ID],
    actions: ["delete"],
  },
];

/**
 * Creates a user who can read the samples of only these channels. The Core holds the
 * data of other specs, which the page then leaves out.
 */
const createReader = async (
  channels: channel.Channel[],
  {
    reads = READS,
    edits = EDITS,
  }: { reads?: resource.ID[]; edits?: TestPolicy[] } = {},
): Promise<Synnax> => {
  // The Core sends each change to a record on a channel of its own.
  const signals = await client.channels.retrieve({ where: { builtin: { eq: true } } });
  const samples = [...channels, ...signals].map(({ key }) =>
    framer.resourceID(key.toString()),
  );
  return await createTestClientWithPolicy(client, [
    { name: "retrieve", objects: [...reads, ...samples], actions: ["retrieve"] },
    ...edits,
  ]);
};

const renderDisk = async (as: Synnax): Promise<void> => {
  await resizePage(1440, 900);
  const { wrapper: Console } = await createConsoleWrapper({ client: as });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      {children}
      <Modals.Stack />
    </Console>
  );
  await act(async () => {
    render(<Disk.Settings />, { wrapper });
  });
};

const createFolder = async (
  init: { parent?: resource.ID } = {},
): Promise<{ key: group.Key; name: string }> =>
  await client.groups.create({ name: uniqueName("folder"), scope: "channel", ...init });

/** Creates channels in the folder, with 160 B each. */
const createChannels = async (
  count: number,
  init: Partial<channel.New>,
): Promise<channel.Channel[]> =>
  await Promise.all(
    Array.from(
      { length: count },
      async () => (await createTestSavedData(client, init)).ch,
    ),
  );

const findLine = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("row", { name: new RegExp(`^${name}`) });

const cellsOf = (line: HTMLElement): Array<string | null> =>
  within(line)
    .getAllByRole("gridcell")
    .map(({ textContent }) => textContent);

/** The names of the lines between the header with the total, and what is no folder. */
const namesOf = (): Array<string | null> =>
  screen
    .getAllByRole("row")
    .slice(2)
    .map((line) => cellsOf(line)[0]);

const createRule = async (init: retention.CreateInput): Promise<retention.Rule> => {
  const rule = await client.retentionRules.create(init);
  onTestFinished(async () => await client.retentionRules.delete(rule.key));
  return rule;
};

const press = async (name: string): Promise<void> => {
  const button = await screen.findByRole("button", { name: new RegExp(`^${name}`) });
  await act(async () => {
    fireEvent.click(button);
  });
};

describe("Disk.Settings", () => {
  it("should list the folders by size, with what is in each of them", async () => {
    const [small, large] = [await createFolder(), await createFolder()];
    const inside = await createFolder({ parent: group.resourceID(large.key) });
    const [one, two, [deep]] = await Promise.all([
      createChannels(1, { group: small.key }),
      createChannels(2, { group: large.key }),
      createChannels(1, { group: inside.key }),
    ]);
    await renderDisk(await createReader([...one, ...two, deep]));
    expect(cellsOf(await findLine(large.name))).toEqual([
      `${large.name}3 channels`,
      "480 B",
      "Never",
    ]);
    expect(cellsOf(await findLine("All channels"))).toEqual([
      "All channels",
      "640 B",
      "Never",
    ]);
    expect(screen.getByText("640 B of saved data")).toBeTruthy();
    expect(namesOf()).toEqual([`${large.name}3 channels`, `${small.name}1 channel`]);
    await press(large.name);
    // The time of each channel is not in the channel.
    expect(cellsOf(await findLine("Timestamps"))).toEqual(["Timestamps", "240 B", ""]);
    expect(cellsOf(await findLine(inside.name))).toEqual([
      `${inside.name}1 channel`,
      "80 B",
      "Never",
    ]);
    await press(large.name);
    await waitFor(() => expect(screen.queryByText("Timestamps")).toBeNull());
  });

  it("should show the folders of the only project, and else the projects", async () => {
    const [a, b] = await Promise.all(
      ["a", "b"].map(
        async (name) => await client.projects.create({ name: uniqueName(name) }),
      ),
    );
    const folder = await createFolder({ parent: project.resourceID(a.key) });
    const [[first], [second]] = await Promise.all([
      createChannels(1, { group: folder.key }),
      createChannels(1, { project: b.key }),
    ]);
    await renderDisk(await createReader([first]));
    await findLine(folder.name);
    expect(namesOf()).toEqual([`${folder.name}1 channel`]);
    cleanup();
    await renderDisk(await createReader([first, second]));
    await findLine(a.name);
    expect(namesOf()).toEqual([`${a.name}1 channel`, `${b.name}1 channel`]);
  });

  it("should put the smallest folders in one line when there are many", async () => {
    const folders = await Promise.all(
      Array.from({ length: 30 }, async () => await createFolder()),
    );
    const channels = await Promise.all(
      folders.map(async ({ key }) => await createChannels(1, { group: key })),
    );
    await renderDisk(await createReader(channels.flat()));
    const rest = await screen.findByRole("row", { name: /smaller folders/ });
    const count = Number(/^\d+/.exec(cellsOf(rest)[0] ?? "")?.[0]);
    // Every folder is there once: on its own, or in the line of the rest.
    expect(namesOf()).toHaveLength(30 - count + 1);
    expect(namesOf().at(-1)).toBe(`${count} smaller folders`);
    const size = Size.bytes(160 * count).toString("semantic");
    expect(cellsOf(rest).slice(1)).toEqual([size, ""]);
  });

  it("should show the largest channels of a folder, and more on request", async () => {
    const folder = await createFolder();
    const channels = await createChannels(20, { group: folder.key });
    await renderDisk(await createReader(channels));
    await findLine(folder.name);
    await press(folder.name);
    // The timestamps are one of the 21 lines.
    const more = await findLine("9 more");
    expect(cellsOf(more)).toEqual(["9 more", "720 B"]);
    await press("9 more");
    await waitFor(() => expect(namesOf()).toHaveLength(1 + 21));
  });

  it("should show the rule that applies, and follow each change to it", async () => {
    const folder = await createFolder();
    const [ch] = await createChannels(1, { group: folder.key });
    await renderDisk(await createReader([ch]));
    expect(cellsOf(await findLine(folder.name))[2]).toBe("Never");
    await press(folder.name);
    const target = group.resourceID(folder.key);
    await createRule({ target, keep: TimeSpan.days(90) });
    await waitFor(async () => {
      expect(cellsOf(await findLine(folder.name))[2]).toBe("90 days");
      expect(cellsOf(await findLine(ch.name))[2]).toBe("90 days");
    });
    await createRule({ target: channel.resourceID(ch.key), keep: TimeSpan.days(7) });
    await waitFor(async () =>
      expect(cellsOf(await findLine(ch.name))[2]).toBe("7 days"),
    );
    expect(cellsOf(await findLine(folder.name))[2]).toBe("90 days");
  });

  it("should open the rule of the folder that the user picks", async () => {
    const folder = await createFolder();
    const channels = await createChannels(1, { group: folder.key });
    await renderDisk(await createReader(channels));
    const line = await findLine(folder.name);
    const rule = within(line).getByRole("button", { name: "Never" });
    await waitFor(() => expect(queryIcon(rule, "edit")).toBeTruthy());
    await act(async () => {
      fireEvent.click(rule);
    });
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(/^Applies to/)).toBeTruthy();
    expect(within(dialog).getAllByText(new RegExp(folder.name)).length).toBeGreaterThan(
      0,
    );
  });

  it("should offer to set the rule and to delete the data of a folder", async () => {
    const folder = await createFolder();
    const channels = await createChannels(1, { group: folder.key });
    await renderDisk(await createReader(channels));
    const line = await findLine(folder.name);
    await openContextMenu(() => line);
    await waitFor(() =>
      expect(readMenuLabels()).toEqual([["Retention rule"], ["Delete data"]]),
    );
  });

  it("should only show the rules to a user who cannot change them", async () => {
    const folder = await createFolder();
    const channels = await createChannels(1, { group: folder.key });
    const target = group.resourceID(folder.key);
    await createRule({ target, keep: TimeSpan.days(90) });
    await renderDisk(await createReader(channels, { edits: [] }));
    const line = await findLine(folder.name);
    const rule = await within(line).findByRole("button", { name: "90 days" });
    // The menu shows once the rights of the user are known.
    await openContextMenu(() => line);
    await waitFor(() => expect(readMenuLabels()).toEqual([["Retention rule"]]));
    expect(queryIcon(rule, "edit")).toBeNull();
    await act(async () => {
      fireEvent.click(rule);
    });
    await waitFor(() => expect(findButton("Close")).toBeTruthy());
  });

  it("should show the disk status of the Core in place of the forecast", async () => {
    const key = "storage_fault/disk_low";
    onTestFinished(async () => await client.statuses.delete([key]));
    const channels = await createChannels(1, {});
    await renderDisk(await createReader(channels));
    const quiet = "No new data in the last 30 days.";
    expect(await screen.findByText(quiet)).toBeTruthy();
    const description = "The disk fills in about 3 days at the current rate.";
    await client.statuses.set(
      status.create({
        key,
        variant: "warning",
        message: "Disk almost full",
        description,
      }),
    );
    expect(await screen.findByText("Disk almost full")).toBeTruthy();
    expect(screen.getByText(description)).toBeTruthy();
    expect(screen.queryByText(quiet)).toBeNull();
    await client.statuses.delete([key]);
    expect(await screen.findByText(quiet)).toBeTruthy();
  });

  it("should give each folder one color, in the bar and in the list", async () => {
    const folders = [await createFolder(), await createFolder()];
    const channels = await Promise.all(
      folders.map(async ({ key }) => await createChannels(1, { group: key })),
    );
    await renderDisk(await createReader(channels.flat()));
    await findLine(folders[0].name);
    const colors = folders.map(({ name }) => {
      const swatch = getBySelector(screen.getByText(name).parentElement!, "i");
      const segment = screen.getByTitle(`${name}: 160 B`);
      const { backgroundColor } = getComputedStyle(swatch);
      expect(getComputedStyle(segment).backgroundColor).toBe(backgroundColor);
      return backgroundColor;
    });
    expect(new Set(colors).size).toBe(2);
  });

  it("should show the sizes to a user who cannot read the colors", async () => {
    const folder = await createFolder();
    const channels = await createChannels(1, { group: folder.key });
    const reads = READS.filter((id) => id !== color.TYPE_RESOURCE_ID);
    await renderDisk(await createReader(channels, { reads }));
    expect(cellsOf(await findLine(folder.name))[1]).toBe("160 B");
  });

  it("should show no chart and no folders before there is data", async () => {
    const empty = await client.channels.create({
      name: uniqueName("empty"),
      dataType: "float64",
    });
    await renderDisk(await createReader([empty]));
    expect(await screen.findByText("0 B of saved data")).toBeTruthy();
    expect(namesOf()).toEqual([]);
    expect(screen.queryByRole("group", { name: "Saved data over time" })).toBeNull();
  });

  it("should say why the sizes did not load, and try again", async () => {
    const folder = await createFolder();
    const user = await createReader(await createChannels(1, { group: folder.key }));
    let broken = true;
    failRequests(
      user,
      (target) => broken && target.endsWith("/frame/disk-usage"),
      new Error("The disk did not answer."),
    );
    await renderDisk(user);
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(screen.getByText(/The disk did not answer\./)).toBeTruthy();
    broken = false;
    await press("Try again");
    expect(await findLine(folder.name)).toBeTruthy();
  });
});
