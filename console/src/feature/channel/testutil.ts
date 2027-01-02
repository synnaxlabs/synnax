// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  channel,
  DataType,
  lineplot,
  NotFoundError,
  type project,
  query,
  type resource,
  type status,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { Access } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, Fragment, type ReactElement, type ReactNode } from "react";
import { expect } from "vitest";

import { Channel } from "@/feature/channel";
import { ProbeMosaic } from "@/feature/panel/testutil";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
import { CSS } from "@/platform/css";
import { findLastButton, isModalDrawn } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { getBySelector } from "@/testutil";

/** Creates a virtual float channel, in project when given. */
export const createVirtualChannel = async (
  client: Synnax,
  project?: project.Key,
): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    project,
  });

/** Creates a calculated channel, and returns the ID of its calculation. */
export const createCalculation = async (client: Synnax): Promise<resource.ID> => {
  const { calculation } = (await createTestCalculatedChannel(client)).payload;
  assertDefined(calculation);
  return { type: "calculation", key: calculation };
};

/**
 * Creates a calculation whose input is deleted, and waits for the error status that
 * the Core then writes to it.
 * @returns the output channel of the calculation and the description of its status.
 */
export const createFailedCalculation = async (
  client: Synnax,
): Promise<{
  output: channel.Channel;
  description: string;
}> => {
  const source = await createVirtualChannel(client);
  const calc = await client.calculations.create({
    name: uniqueName("calc"),
    expression: `return ${source.name} * 2`,
  });
  await client.channels.delete(source.key);
  const description = await waitFor(async () => {
    const { status } = await client.calculations.retrieve({
      key: calc.key,
      includeStatus: true,
    });
    expect(status?.variant).toEqual("error");
    expect(status?.description).toBeTruthy();
    return status?.description ?? "";
  });
  return { output: await client.channels.retrieve(calc.output), description };
};

/** Returns the text of a program that names the channel at path. */
export const programText = (path: string): string =>
  `func a() f64 {\n    return ${path}\n}`;

/** Creates a program whose text names the channel at path. */
export const createProgram = async (client: Synnax, path: string): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: { mode: "text", text: { raw: programText(path) } },
  });

/** Reads the text that the Core stores for the program. */
export const readProgram = async (
  client: Synnax,
  program: arc.Arc,
): Promise<string> => {
  const { source } = await client.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

/**
 * Creates a Modbus read task, on a rack and server of its own, that reads channels.
 * @param entry - The fields of each entry that differ from those of a coil.
 */
export const createReadTask = async (
  client: Synnax,
  channels: channel.Key[],
  entry: object = {},
): Promise<task.Task> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const server = await client.modbus.servers.create({
    rack: rack.key,
    name: uniqueName("plc"),
    connection: { transport: "tcp", address: { host: "127.0.0.1", port: 502 } },
  });
  return await rack.createTask({
    name: uniqueName("read"),
    type: "modbus_read",
    config: {
      device: server.key,
      channels: channels.map((ch, i) => ({
        type: "coil",
        key: `coil-${i}`,
        channel: ch,
        ...entry,
      })),
    },
  });
};

/** Creates a status that the channel with key owns, which goes with the channel. */
export const createAlarm = async (
  client: Synnax,
  key: channel.Key,
  name: string = uniqueName("alarm"),
): Promise<status.Status> =>
  await client.statuses.set({
    key: uniqueName("status"),
    name,
    variant: "warning",
    message: "Near its limit",
    time: TimeStamp.now(),
    owner: channel.resourceID(key),
  });

/** Creates a channel for each name, with an alarm of that name that it owns. */
export const createAlarmed = async (
  client: Synnax,
  names: string[],
): Promise<{ channels: channel.Channel[]; alarms: status.Status[] }> => {
  const channels = await Promise.all(
    names.map(async () => await createVirtualChannel(client)),
  );
  const alarms = await Promise.all(
    channels.map(async ({ key }, i) => await createAlarm(client, key, names[i])),
  );
  return { channels, alarms };
};

/** The spinner that the delete dialog shows while its first plan is slow. */
const LISTING = "Listing the records that this delete touches";

/**
 * Waits until the delete dialog shows its first plan and, when it lists a pick, gives
 * the focus to the first pick. That focus closes a selector opened before it.
 */
const waitForShown = async (): Promise<void> =>
  await waitFor(() => {
    const frame = document.querySelector<HTMLElement>(`.${CSS.B("impact")}`);
    assertDefined(frame);
    expect(isModalDrawn()).toBe(true);
    // A slow first plan shows the dialog with this spinner and no pick yet.
    expect(within(frame).queryByText(LISTING)).toBeNull();
    const first = frame.querySelector(
      `.${CSS.BE("impact", "pick")} :is(input, button)`,
    );
    if (first != null) expect(first).toHaveFocus();
  });

/**
 * Opens the channel tree menu of channels, as client, and returns its Delete item.
 * extra renders beside the menu, such as a feed of the statuses that the dialog adds.
 */
export const findDeleteItem = async (
  client: Synnax,
  channels: channel.Channel[],
  extra?: ReactNode,
): Promise<HTMLElement> => {
  const menu = Channel.TREE_ITEMS.channel.ContextMenu;
  assertDefined(menu);
  await renderTreeContextMenu(menu, {
    client,
    resources: channels.map((ch) =>
      createResource(channel.resourceID(ch.key), ch.name),
    ),
    extra,
  });
  return await screen.findByText("Delete");
};

/**
 * Opens the delete dialog of channels from the menu of findDeleteItem, and waits until
 * it shows.
 */
export const openDelete = async (
  ...args: Parameters<typeof findDeleteItem>
): Promise<void> => {
  fireEvent.click(await findDeleteItem(...args));
  await waitForShown();
};

/** Returns the drawn box of a check, inside the larger area that takes its click. */
export const boxOf = (check: HTMLElement): Element => {
  const box = check.nextElementSibling;
  assertDefined(box);
  return box;
};

/**
 * Finds the selector of the pick for the record named name in the delete dialog, once
 * the dialog shows. The dialog focuses its first pick control when it shows, which
 * closes a selector opened before.
 */
export const findChoiceOf = async (name: string): Promise<HTMLElement> => {
  const choice = await screen.findByRole("button", {
    name: (accessible) => accessible.startsWith(`${name} `),
  });
  await waitFor(() => expect(isModalDrawn()).toBe(true));
  return choice;
};

/** Picks option, by its name, in the selector of the record named name. */
export const pickChoice = async (name: string, option: string): Promise<void> => {
  fireEvent.click(await findChoiceOf(name));
  fireEvent.click(
    await screen.findByRole("option", {
      name: (accessible) => accessible.startsWith(option),
    }),
  );
};

/** Waits until the dialog draws and its Delete button takes a click. */
export const waitForDelete = async (): Promise<void> =>
  await waitFor(() => {
    expect(isModalDrawn()).toBe(true);
    expect(findLastButton("Delete").getAttribute("aria-disabled")).toBeNull();
  });

/** Waits until retrieve rejects with a not-found error. */
export const expectGone = async (retrieve: () => Promise<unknown>): Promise<void> =>
  await waitFor(async () => {
    await expect(retrieve()).rejects.toSatisfy((e) => NotFoundError.matches(e));
  });

/** Returns tree items that host channels under the host root, outside any group. */
export const hostChannels = (...channels: { key: channel.Key }[]) =>
  createHostItems((c) => [
    Tree.createSource(
      c.channels,
      query.keysRequest(channels.map((ch) => ch.key)),
      (ch) => Tree.toResource("channel")(ch.payload),
    ),
  ]);

const PLOT_GRANTED = "plot granted";

const PlotGrantProbe = (): ReactElement | null =>
  Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID)
    ? createElement("span", null, PLOT_GRANTED)
    : null;

/** An empty layout to drop channels on. {@link findPlotLayout} finds it. */
export const PLOT_LAYOUT = createElement(
  Fragment,
  null,
  createElement(PlotGrantProbe),
  createElement(ProbeMosaic, { types: ["lineplot"] }),
);

/**
 * Finds the {@link PLOT_LAYOUT} once the plot grant has loaded. A channel drag carries
 * no plot before that.
 */
export const findPlotLayout = async (): Promise<HTMLElement> => {
  await screen.findByText("Create panel");
  await screen.findByText(PLOT_GRANTED);
  return getBySelector(document, ".console-mosaic--empty");
};
