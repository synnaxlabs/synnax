// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  channel,
  DataType,
  group,
  impact,
  lineplot,
  type resource,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { renderMenuItem } from "@/platform/device/testutil";
import { Handle } from "@/platform/handle";

const client = createTestClient();

const randomHandle = (): string => `h_${id.create().toLowerCase()}`;

describe("Handle.ChangeMenuItem", () => {
  let project: string;
  beforeAll(async () => {
    project = (await client.projects.create({ name: `Fridge ${id.create()}` })).key;
  });

  const createPlot = async (handle: string): Promise<lineplot.Key> =>
    (await client.linePlots.create({ project, name: `Temps ${handle}`, handle })).key;

  const openFor = async (target: resource.ID): Promise<HTMLInputElement> => {
    await renderMenuItem(<Handle.ChangeMenuItem id={target} />, { client });
    fireEvent.click(await screen.findByText("Change handle"));
    return await screen.findByRole("textbox");
  };

  const open = async (key: lineplot.Key): Promise<HTMLInputElement> =>
    await openFor(lineplot.resourceID(key));

  const save = (input: HTMLInputElement, value: string): void => {
    fireEvent.change(input, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
  };

  it("should save a new handle and close", async () => {
    const handle = randomHandle();
    const key = await createPlot(handle);
    const input = await open(key);
    expect(input.value).toEqual(handle);
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });

  const TEXTS: [string, string, () => Promise<resource.ID>][] = [
    [
      "a line plot",
      "Scripts refer to this line plot by its handle. A handle you set no longer follows the name, and scripts that use the old handle stop working. We recommend that you rename the line plot instead.",
      async () => lineplot.resourceID(await createPlot(randomHandle())),
    ],
    [
      "a device",
      "Scripts refer to this device by its handle. A handle you set no longer follows the name, and scripts that use the old handle stop working. We recommend that you rename the device instead.",
      async () => {
        const { key } = await client.labjack.devices.create({
          rack: (await client.racks.create({ name: `Rack ${id.create()}` })).key,
          name: `T7 ${id.create()}`,
          serial: Math.floor(Math.random() * 0xfffffffe) + 1,
          connection: "LJM_ctUSB",
          model: "t7",
        });
        return { type: "labjack_device", key };
      },
    ],
    [
      "an Arc",
      "Scripts refer to this Arc by its handle. A handle you set no longer follows the name, and scripts that use the old handle stop working. We recommend that you rename the Arc instead.",
      async () =>
        arc.resourceID(
          (await client.arcs.create({ name: randomHandle(), type: "module" })).key,
        ),
    ],
    [
      "an Arc folder",
      "Scripts refer to this folder by its handle. A handle you set no longer follows the name, and scripts that use the old handle stop working. We recommend that you rename the folder instead.",
      async () => {
        const { key: parent } = await client.arcs.folders.retrieveRoot();
        const created = await client.arcs.folders.create({
          name: randomHandle(),
          parent,
        });
        return arc.folder.resourceID(created.key);
      },
    ],
  ];

  it.each(TEXTS)(
    "should say what a new handle of %s costs",
    async (_, text, create) => {
      await openFor(await create());
      expect(screen.getByText(text)).toBeTruthy();
    },
  );

  it.each([
    [
      "a channel",
      "Tank pressure",
      "A handle you set no longer follows the name, and files and scripts that use the old handle stop working.",
    ],
    // Its handle still follows the next name.
    [
      "a channel with no name",
      "",
      "Files and scripts that use the old handle stop working.",
    ],
  ])("should say what a new handle of %s costs", async (_, name, cost) => {
    const { key } = await client.channels.create({
      name,
      handle: randomHandle(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await renderMenuItem(
      <Handle.ChangeMenuItem
        id={channel.resourceID(key)}
        changeOf={(handle) => impact.editChannel(key, { handle })}
      />,
      { client },
    );
    fireEvent.click(await screen.findByText("Change handle"));
    await screen.findByText(
      `Files, scripts, and Arc automations refer to this channel by its handle. ${cost} We recommend that you rename the channel instead.`,
    );
  });

  it("should say what a new handle of a channel folder costs", async () => {
    const { key } = await client.groups.create({
      scope: "channel",
      name: `Tank ${id.create()}`,
    });
    await renderMenuItem(
      <Handle.ChangeMenuItem
        id={group.resourceID(key)}
        changeOf={(handle) => impact.editGroup(key, { handle })}
      />,
      { client },
    );
    fireEvent.click(await screen.findByText("Change handle"));
    await screen.findByText(
      "Files, scripts, and Arc automations refer to this folder by its handle. A handle you set no longer follows the name, and files and scripts that use the old handle stop working. We recommend that you rename the folder instead.",
    );
  });

  it("should show why the Core refuses a handle and save a free one", async () => {
    const taken = randomHandle();
    await createPlot(taken);
    const key = await createPlot(randomHandle());
    const input = await open(key);
    save(input, taken);
    await screen.findByText(new RegExp(`with the handle ${taken} already exists`));
    expect(input.value).toEqual(taken);
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect((await client.linePlots.retrieve(key)).handle).toEqual(next);
  });

  it("should show in the prompt why the Core refuses the planned change", async () => {
    const create = async (): Promise<channel.Channel> =>
      await client.channels.create({
        name: "Tank pressure",
        handle: randomHandle(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
    const [held, ch] = [await create(), await create()];
    await renderMenuItem(
      <Handle.ChangeMenuItem
        id={channel.resourceID(ch.key)}
        changeOf={(handle) => impact.editChannel(ch.key, { handle })}
      />,
      { client },
    );
    fireEvent.click(await screen.findByText("Change handle"));
    const input = await screen.findByRole<HTMLInputElement>("textbox");
    expect(input.value).toEqual(ch.handle);
    save(input, held.handle);
    await screen.findByText(new RegExp(`the handle ${held.handle} already exists`));
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    const next = randomHandle();
    save(input, next);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    expect(await client.channels.retrieve(ch.key)).toMatchObject({
      name: "Tank pressure",
      handle: next,
    });
  });
});
