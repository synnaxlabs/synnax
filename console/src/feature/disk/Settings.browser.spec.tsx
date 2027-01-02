// Copyright 2027 Synnax Labs, Inc.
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
import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";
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
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Disk } from "@/feature/disk";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { createTestSavedData } from "@/platform/saved-data/testutil";
import {
  centerOf,
  createConsoleWrapper,
  getBySelector,
  getCaret,
  guideLineOf,
  guideLinesShown,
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

/**
 * What a user reads who sees only this folder and channel, because the page loads again
 * when another spec adds one that the user sees.
 */
const readsOnly = (folder: group.Key, ch: channel.Key): resource.ID[] => [
  ...READS.filter(({ type }) => type !== "channel" && type !== "group"),
  group.resourceID(folder),
  channel.resourceID(ch),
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

/**
 * Creates channels in the folder, with 160 B each. Each one opens a socket, and
 * Chromium holds back many at once for seconds: use createWrittenTogether for many.
 */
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

/** Adds a disk to each answer, because a test Core keeps its data in memory. */
const addDisk = (client: Synnax, disk: framer.DiskSpace): void => {
  const read = client.diskUsage.bind(client);
  const spy = vi
    .spyOn(client, "diskUsage")
    .mockImplementation(async (...args) => ({ ...(await read(...args)), disk }));
  onTestFinished(() => spy.mockRestore());
};

/**
 * Creates channels in the folders, as many in each as counts says, and writes them
 * together. Each holds 80 B, and one set of timestamps of 80 B is for all of them.
 */
const createWrittenTogether = async (
  counts: Array<[folder: group.Key, count: number]>,
): Promise<channel.Channel[]> => {
  const channels = await client.channels.create(
    counts.flatMap(([folder, count]) =>
      Array.from({ length: count }, () => ({
        name: uniqueName("data"),
        dataType: "float64",
        group: folder,
      })),
    ),
  );
  const start = TimeStamp.seconds(1e8);
  const seconds = Array.from({ length: 10 }, (_, i) => i);
  await client.write(start, {
    time: seconds.map((second) => start.add(TimeSpan.seconds(second))),
    ...Object.fromEntries(channels.map(({ key }) => [key, seconds])),
  });
  return channels;
};

/** Hovers the middle of the chart, and reads the size of the folder in its card. */
const readOver = (folder: string): string | null => {
  const chart = screen.getByRole("group", { name: "Saved data over time" });
  const { left, top, width, height } = chart.getBoundingClientRect();
  fireEvent.pointerMove(chart, {
    clientX: left + width / 2,
    clientY: top + height / 2,
  });
  const name = within(chart).queryByText(folder);
  return name == null ? null : getBySelector(name, "b").textContent;
};

/** Makes each reading of the clock a minute later, so each answer is old at once. */
const hurry = (): void => {
  const now = performance.now.bind(performance);
  const minute = TimeSpan.minutes(1).milliseconds;
  let readings = 0;
  const spy = vi
    .spyOn(performance, "now")
    .mockImplementation(() => now() + ++readings * minute);
  onTestFinished(() => spy.mockRestore());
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
    expect(screen.getByText("Synnax uses 640 B")).toBeTruthy();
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
    const channels = await createWrittenTogether(folders.map(({ key }) => [key, 1]));
    await renderDisk(await createReader(channels));
    const rest = await screen.findByRole("row", { name: /smaller folders/ });
    const count = Number(/^\d+/.exec(cellsOf(rest)[0] ?? "")?.[0]);
    // Every folder is there once: on its own, or in the line of the rest.
    expect(namesOf()).toHaveLength(30 - count + 1);
    expect(namesOf().at(-1)).toBe(`${count} smaller folders`);
    // The lines split the 80 B of timestamps that all of the folders share.
    const size = Math.round(80 * count + 80 / namesOf().length);
    expect(cellsOf(rest).slice(1)).toEqual([Size.bytes(size).toString("semantic"), ""]);
  });

  it("should show the largest channels of a folder, and more on request", async () => {
    const folder = await createFolder();
    const channels = await createWrittenTogether([[folder.key, 20]]);
    await renderDisk(await createReader(channels));
    await findLine(folder.name);
    await press(folder.name);
    // The timestamps are one of the 21 lines.
    const more = await findLine("9 more");
    expect(cellsOf(more)).toEqual(["9 more", "720 B"]);
    await press("9 more");
    await waitFor(() => expect(namesOf()).toHaveLength(1 + 21));
  });

  it("should list channels whose sizes read the same in order of name", async () => {
    const folder = await createFolder();
    const channels = await client.channels.create(
      ["a", "b", "c"].map((name) => ({
        name: uniqueName(name),
        dataType: "float64",
        group: folder.key,
      })),
    );
    const start = TimeStamp.seconds(1e8);
    await Promise.all(
      [2_510, 2_550, 2_551].map(async (count, i) => {
        const samples = Array.from({ length: count }, (_, sample) => sample);
        await client.write(start, {
          time: samples.map((sample) => start.add(TimeSpan.milliseconds(sample))),
          [channels[i].key]: samples,
        });
      }),
    );
    await renderDisk(await createReader(channels));
    await findLine(folder.name);
    await press(folder.name);
    const [a, b, c] = channels.map(({ name }) => name);
    const sizes = await Promise.all(
      [a, b, c].map(async (name) => cellsOf(await findLine(name))[1]),
    );
    expect(sizes).toEqual(["20.1 KB", "20.4 KB", "20.4 KB"]);
    const names = new Set<string | null>([a, b, c]);
    expect(namesOf().filter((name) => names.has(name))).toEqual([b, c, a]);
  });

  it("should draw a guide line under the caret of an open folder on hover", async () => {
    const folder = await createFolder();
    const [ch] = await createWrittenTogether([[folder.key, 1]]);
    await renderDisk(await createReader([ch]));
    const caret = centerOf(getCaret(await findLine(folder.name)));
    await press(folder.name);
    const line = await findLine(ch.name);
    expect(Math.abs(guideLineOf(line) - caret)).toBeLessThan(1);
    expect(guideLinesShown(line)).toBe(false);
    await userEvent.hover(line);
    expect(guideLinesShown(line)).toBe(true);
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

  it("should separate what Synnax uses from what other files use", async () => {
    const folder = await createFolder();
    const user = await createReader(await createChannels(1, { group: folder.key }));
    addDisk(user, {
      size: Size.kilobytes(10),
      free: Size.bytes(480),
      reserve: Size.bytes(80),
    });
    await renderDisk(user);
    expect(await screen.findByText("Synnax uses 160 B")).toBeTruthy();
    expect(screen.getByText("480 B free")).toBeTruthy();
    const others = "Other files use 9.4 KB of this 10 KB disk.";
    expect(screen.getByText(others)).toBeTruthy();
    expect(await screen.findByText("Not filling up")).toBeTruthy();
    // The bar holds only what Synnax uses and what is free.
    const segment = screen.getByTitle(`${folder.name}: 160 B`);
    const share = segment.clientWidth / segment.parentElement!.clientWidth;
    expect(share).toBeCloseTo(0.25, 2);
    expect(namesOf()).toEqual([`${folder.name}1 channel`]);
  });

  it("should count deleted data until its space is free", async () => {
    const folder = await createFolder();
    const { ch, between } = await createTestSavedData(client, { group: folder.key });
    await client.delete([ch.key], between(1, 6));
    const user = await createReader([ch]);
    addDisk(user, {
      size: Size.bytes(1000),
      free: Size.bytes(480),
      reserve: Size.bytes(80),
    });
    await renderDisk(user);
    expect(await screen.findByText("Synnax uses 160 B")).toBeTruthy();
    // Deleted data is not in the other files too.
    const others = "Other files use 360 B of this 1 KB disk.";
    expect(screen.getByText(others)).toBeTruthy();
    const name = "Deleted data, space not free yet";
    const line = await findLine(name);
    expect(cellsOf(line)).toEqual([name, "80 B"]);
    const kept = screen.getByTitle(`${folder.name}: 80 B`);
    expect(getComputedStyle(kept).opacity).toBe("1");
    fireEvent.pointerEnter(line);
    await waitFor(() => expect(getComputedStyle(kept).opacity).toBe("0.35"));
    expect(getComputedStyle(screen.getByTitle(`${name}: 80 B`)).opacity).toBe("1");
  });

  it("should split the timestamps that folders share between them", async () => {
    const [a, b] = [await createFolder(), await createFolder()];
    const channels = await createWrittenTogether([
      [a.key, 1],
      [b.key, 1],
    ]);
    await renderDisk(await createReader(channels));
    expect(cellsOf(await findLine("All channels"))[1]).toBe("240 B");
    expect(cellsOf(await findLine(a.name))[1]).toBe("120 B");
    expect(cellsOf(await findLine(b.name))[1]).toBe("120 B");
  });

  it("should move a channel to its new folder in the chart too", async () => {
    const [from, to] = [await createFolder(), await createFolder()];
    const channels = await createWrittenTogether([
      [from.key, 4],
      [to.key, 1],
    ]);
    await renderDisk(await createReader(channels));
    await waitFor(() => expect(readOver(from.name)).toBe("36 B"));
    expect(readOver(to.name)).toBe("12 B");
    await client.channels.setGroup([channels[0].key], to.key);
    await waitFor(() => expect(readOver(to.name)).toBe("20 B"));
    expect(readOver(from.name)).toBe("28 B");
  });

  it("should dim the other folders while the pointer is on one", async () => {
    const [a, b] = [await createFolder(), await createFolder()];
    const channels = await createWrittenTogether([
      [a.key, 1],
      [b.key, 1],
    ]);
    await renderDisk(await createReader(channels));
    const line = await findLine(a.name);
    const opacities = (): string[] =>
      [a, b].map(
        ({ name }) => getComputedStyle(screen.getByTitle(`${name}: 120 B`)).opacity,
      );
    expect(opacities()).toEqual(["1", "1"]);
    fireEvent.pointerEnter(line);
    await waitFor(() => expect(opacities()).toEqual(["1", "0.35"]));
    fireEvent.pointerLeave(line);
    await waitFor(() => expect(opacities()).toEqual(["1", "1"]));
  });

  it("should show only the total to a user who cannot read the channels", async () => {
    const channels = await createChannels(1, {});
    const reads = READS.filter((id) => id !== channel.TYPE_RESOURCE_ID);
    await renderDisk(await createReader(channels, { reads }));
    expect(await screen.findByText("Synnax uses 160 B")).toBeTruthy();
    expect(namesOf()).toEqual([]);
    expect(screen.queryByRole("group", { name: "Saved data over time" })).toBeNull();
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
    expect(await screen.findByText("Synnax uses 0 B")).toBeTruthy();
    expect(namesOf()).toEqual([]);
    expect(screen.queryByRole("group", { name: "Saved data over time" })).toBeNull();
  });

  it("should say why the sizes did not load, and try again", async () => {
    const folder = await createFolder();
    const [ch] = await createChannels(1, { group: folder.key });
    const user = await createReader([ch], { reads: readsOnly(folder.key, ch.key) });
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

  // The page is in no tab here, as on the project splash.
  it("should follow the data that comes in", async () => {
    const folder = await createFolder();
    const { ch, at } = await createTestSavedData(client, { group: folder.key });
    hurry();
    await renderDisk(
      await createReader([ch], { reads: readsOnly(folder.key, ch.key) }),
    );
    expect(cellsOf(await findLine(folder.name))[1]).toBe("160 B");
    await client.write(at(20), { time: [at(20), at(21)], [ch.key]: [1, 2] });
    await waitFor(async () =>
      expect(cellsOf(await findLine(folder.name))[1]).toBe("192 B"),
    );
  });

  it("should say that the sizes did not load again, until they do", async () => {
    const folder = await createFolder();
    const [ch] = await createChannels(1, { group: folder.key });
    const user = await createReader([ch], { reads: readsOnly(folder.key, ch.key) });
    let broken = false;
    failRequests(
      user,
      (target) => broken && target.endsWith("/frame/disk-usage"),
      new Error("The disk did not answer."),
    );
    hurry();
    await renderDisk(user);
    await waitFor(() => expect(readOver(folder.name)).not.toBeNull());
    broken = true;
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(cellsOf(await findLine(folder.name))[1]).toBe("160 B");
    expect(readOver(folder.name)).not.toBeNull();
    broken = false;
    expect(await screen.findByText(/^Saved data per/)).toBeTruthy();
  });

  it("should say so with no chart too", async () => {
    const channels = await createChannels(1, {});
    const reads = READS.filter((id) => id !== channel.TYPE_RESOURCE_ID);
    const user = await createReader(channels, { reads });
    let broken = false;
    failRequests(
      user,
      (target) => broken && target.endsWith("/frame/disk-usage"),
      new Error("The disk did not answer."),
    );
    hurry();
    await renderDisk(user);
    await screen.findByText("Synnax uses 160 B");
    expect(screen.queryByText("Failed to read the saved data")).toBeNull();
    broken = true;
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(screen.getByText("Synnax uses 160 B")).toBeTruthy();
    broken = false;
    await waitFor(() =>
      expect(screen.queryByText("Failed to read the saved data")).toBeNull(),
    );
  });

  it("should keep the page while the sizes do not load again", async () => {
    const [from, to] = [await createFolder(), await createFolder()];
    const channels = await createWrittenTogether([[from.key, 2]]);
    const user = await createReader(channels);
    let broken = false;
    const { failed } = failRequests(
      user,
      (target) => broken && target.endsWith("/frame/disk-usage"),
      new Error("The disk did not answer."),
    );
    hurry();
    await renderDisk(user);
    await screen.findByText(/^Saved data per/);
    broken = true;
    await client.channels.setGroup([channels[0].key], to.key);
    await findLine(to.name);
    // Only the chart says so, and it keeps its bars.
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(readOver(from.name)).not.toBeNull();
    const before = failed();
    await waitFor(() => expect(failed()).toBeGreaterThan(before + 2));
    expect(await findLine(from.name)).toBeTruthy();
    expect(await findLine(to.name)).toBeTruthy();
  });

  it("should say that the folders and their rules did not load", async () => {
    const user = await createReader([]);
    failRequests(user, "/retention/rule/retrieve", new Error("The rules are gone."));
    await renderDisk(user);
    const message = "Failed to read the folders and their retention rules";
    expect(await screen.findByText(message)).toBeTruthy();
    expect(screen.getByText(/The rules are gone\./)).toBeTruthy();
  });
});
