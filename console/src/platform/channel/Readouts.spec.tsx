// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, connection, TimeSpan, TimeStamp } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/platform/channel";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
};

const START = TimeStamp.now().sub(TimeSpan.minutes(5));

const write = async (
  { key }: channel.Channel,
  value: number,
  after = TimeSpan.ZERO,
): Promise<void> => {
  const time = START.add(after);
  await client.write(time, key, value, { time });
};

/** Creates a stored channel whose newest sample is the value. */
const createSampled = async (value: number): Promise<channel.Channel> => {
  const ch = await newStoredChannel(client);
  await write(ch, value);
  return ch;
};

const { Counted, counts, reset } = createRenderCounter();

interface SurfaceProps {
  channels: channel.Channel[];
  visible?: boolean;
}

/** A surface with one line for each entry of channels. */
const Surface = ({ channels, visible = true }: SurfaceProps): ReactElement => (
  <Synnax.TestProvider client={client} status={CONNECTED}>
    <Channel.Readouts visible={visible}>
      {channels.map((ch, i) => (
        <Counted key={i} id={String(ch.key)}>
          <Channel.Readout channel={ch} />
        </Counted>
      ))}
    </Channel.Readouts>
  </Synnax.TestProvider>
);

const renderSurface = async (props: SurfaceProps) => {
  const read = vi.spyOn(client, "readLatest");
  onTestFinished(() => read.mockRestore());
  const { wrapper } = await createConsoleWrapper({ client });
  const { rerender } = render(<Surface {...props} />, { wrapper });
  return { read, show: (next: SurfaceProps) => rerender(<Surface {...next} />) };
};

describe("Readouts", () => {
  it("should read nothing while hidden, and read once it shows", async () => {
    const channels = [await createSampled(42.25)];
    const { read, show } = await renderSurface({ channels, visible: false });
    await expectAlways(
      () => expect(read).not.toHaveBeenCalled(),
      TimeSpan.milliseconds(300),
    );
    show({ channels });
    expect(await screen.findByText("42.3")).toBeTruthy();
  });

  it("should start to read when its first line shows, and stop after its last", async () => {
    const ch = await createSampled(42.25);
    const { read, show } = await renderSurface({ channels: [] });
    await expectAlways(
      () => expect(read).not.toHaveBeenCalled(),
      TimeSpan.milliseconds(300),
    );
    show({ channels: [ch] });
    expect(await screen.findByText("42.3")).toBeTruthy();
    show({ channels: [] });
    read.mockClear();
    await expectAlways(
      () => expect(read).not.toHaveBeenCalled(),
      TimeSpan.milliseconds(1500),
    );
    show({ channels: [ch] });
    await waitFor(() => expect(read).toHaveBeenCalledWith([ch.key], 1));
  });

  it("should read a channel that has several lines once", async () => {
    const [a, b] = [await createSampled(42.25), await createSampled(17.75)];
    const { read } = await renderSurface({ channels: [a, b, a] });
    expect(await screen.findAllByText("42.3")).toHaveLength(2);
    expect(read).toHaveBeenLastCalledWith([a.key, b.key], 1);
  });

  it("should render again only the line whose value changed", async () => {
    const [still, moving] = [await createSampled(42.25), await createSampled(17.75)];
    await renderSurface({ channels: [still, moving] });
    await screen.findByText("17.8");
    reset();
    await write(moving, 18.25, TimeSpan.seconds(1));
    await screen.findByText("18.3", undefined, { timeout: 5000 });
    expect(counts.get(String(still.key))).toBeUndefined();
    expect(counts.get(String(moving.key))).toBe(1);
  });
});
