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

  it("should show the point that matches the most words of a channel with many", async () => {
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

  it("should show its children when the name holds the words that the point does not", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "AIN2");
    const byNames = `${channel.name} ${device.name}`;
    const byOtherName = `${device.name} eio0`;
    const { container } = render(
      <>
        <Channel.MatchedPoint channel={channel} term={byNames}>
          {FOLDER}
        </Channel.MatchedPoint>
        {", "}
        <Channel.MatchedPoint channel={channel} term={byOtherName}>
          {FOLDER}
        </Channel.MatchedPoint>
        {", "}
        <Channel.MatchedPoint channel={channel} term={device.name}>
          {FOLDER}
        </Channel.MatchedPoint>
      </>,
      { wrapper: await createAsyncSynnaxWrapper({ client }) },
    );
    await waitFor(() =>
      expect(container.textContent).toBe(`${FOLDER}, ${device.name} AIN2, ${FOLDER}`),
    );
  });

  it("should show its children for a channel that matches a part of the term by its name", async () => {
    const { channel, device } = await newPortChannel(client, uniqueName("daq"), "AIN2");
    const { container } = render(
      <>
        <Channel.MatchedPoint channel={channel} term={`${device.name} ain9`}>
          {FOLDER}
        </Channel.MatchedPoint>
        {", "}
        <Channel.MatchedPoint channel={channel} term={`${device.name} valve`}>
          {FOLDER}
        </Channel.MatchedPoint>
        {", "}
        <Channel.MatchedPoint channel={channel} term={`${device.name} ain2`}>
          {FOLDER}
        </Channel.MatchedPoint>
      </>,
      { wrapper: await createAsyncSynnaxWrapper({ client }) },
    );
    await waitFor(() =>
      expect(container.textContent).toBe(`${FOLDER}, ${FOLDER}, ${device.name} AIN2`),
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
