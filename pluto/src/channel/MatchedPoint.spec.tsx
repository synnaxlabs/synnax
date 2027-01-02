// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  createTestClient,
  newPortChannel,
  newVirtualChannel,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const FOLDER = "engine.ox";

describe("Channel.MatchedPoint", () => {
  const client = createTestClient();

  const renderPoint = async (
    channel: Channel.MatchedPointProps["channel"],
    term?: string,
  ): Promise<HTMLElement> => {
    const { container } = render(
      <Channel.MatchedPoint channel={channel} term={term}>
        {FOLDER}
      </Channel.MatchedPoint>,
      { wrapper: await createAsyncSynnaxWrapper({ client }) },
    );
    return container;
  };

  it("should show the device and the port that the term matches, with the words marked", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "AIN2");
    const container = await renderPoint(channel, `${device.name} ain2`);
    await waitFor(() => expect(container.textContent).toBe(`${device.name} AIN2`));
    const marks = [...container.querySelectorAll("mark")].map((m) => m.textContent);
    expect(marks).toEqual([device.name, "AIN2"]);
  });

  it("should show the port that the term calls by its other name", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "DIO8");
    const container = await renderPoint(channel, `${device.name} eio`);
    await waitFor(() => expect(container.textContent).toBe(`${device.name} DIO8`));
  });

  it("should show the point that the term matches of a channel with many", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "AIN2");
    const rack = await client.racks.create({ name: uniqueName("rack") });
    await rack.createTask({
      name: uniqueName("read"),
      type: "labjack_read",
      config: {
        device: device.key,
        channels: [{ type: "analog", key: "0", channel: channel.key, port: "AIN3" }],
      },
    });
    const container = await renderPoint(channel, `${device.name} ain3`);
    await waitFor(() => expect(container.textContent).toBe(`${device.name} AIN3`));
  });

  it("should show its children when no point holds every word of the term", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "DIO8");
    const terms = [
      device.name,
      `${channel.name} ${device.name}`,
      `${device.name} dio9`,
      `${device.name} fio7`,
      `${device.name} valve`,
      `${device.name} dio8`,
    ];
    const { container } = render(
      terms.map((term) => (
        <p key={term}>
          <Channel.MatchedPoint channel={channel} term={term}>
            {FOLDER}
          </Channel.MatchedPoint>
        </p>
      )),
      { wrapper: await createAsyncSynnaxWrapper({ client }) },
    );
    await waitFor(() =>
      expect([...container.querySelectorAll("p")].map((p) => p.textContent)).toEqual([
        ...Array.from({ length: terms.length - 1 }, () => FOLDER),
        `${device.name} DIO8`,
      ]),
    );
  });

  it.each([
    ["the term matches the name", (name: string) => name],
    ["there is no term", () => undefined],
  ])("should show its children when %s", async (_, termOf) => {
    const { channel } = await newPortChannel(client, uniqueName("daq"), "AIN2");
    const container = await renderPoint(channel, termOf(channel.name));
    expect(container.textContent).toBe(FOLDER);
  });

  it("should show its children for a channel that no task holds", async () => {
    const ch = await newVirtualChannel(client);
    const container = await renderPoint(ch, "daq ain2");
    await client.channels.retrieve({ key: ch.key, includeUses: true });
    expect(container.textContent).toBe(FOLDER);
  });
});
