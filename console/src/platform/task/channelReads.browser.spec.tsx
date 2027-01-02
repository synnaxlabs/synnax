// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, NotFoundError, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  requestsTo,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";
import { expectNameError, renderInTaskFormWithClient } from "@/platform/task/testutil";

interface Row extends Task.Channel {
  channel: channel.Key;
  name: string;
}

const path = deep.path<{ config: { channels: Row[]; channel: channel.Key } }>();

const RETRIEVE = "/channel/retrieve";

const ListItem = ({ itemKey, tareable, ...rest }: Task.ChannelListItemProps) => {
  const row = path.config.channels[itemKey];
  const { channel, disabled } = Form.useFieldValue(row);
  return (
    <Select.Item itemKey={itemKey} {...rest}>
      {!disabled && (
        <Task.ChannelName channel={channel} path={row.channel} namePath={row.name} />
      )}
    </Select.Item>
  );
};

const listItem = Component.renderProp(ListItem);

const List = () => (
  <Task.Views.ChannelList<Row>
    path={path.config.channels}
    listItem={listItem}
    selected={[]}
    onSelect={vi.fn()}
    rowErrors={{
      rowName: ({ key }) => `port${key}`,
      fields: Task.Views.CHANNEL_FIELDS,
    }}
  />
);

const author = createTestClient();

const createChannels = async (count: number): Promise<channel.Channel[]> =>
  await author.channels.create(
    Array.from({ length: count }, () => ({
      name: uniqueName("read"),
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );

const toRows = (channels: Pick<channel.Channel, "key">[]): Row[] =>
  channels.map(({ key }, i) => ({
    key: String(i),
    disabled: false,
    channel: key,
    name: "",
  }));

const hasKey = (req: unknown, keys: Iterable<channel.Key>): boolean => {
  const numbers = JSON.stringify(req).match(/\d+/g)?.map(Number) ?? [];
  return Array.from(keys).some((key) => numbers.includes(key));
};

/**
 * A client that holds none of the channels, and that fails each read of a channel in
 * failing.
 */
const createFailingClient = (
  error: Error,
  channels: Pick<channel.Channel, "key">[],
) => {
  // The client also reports the failure of its own background reads.
  const client = createTestClient({ onInternalError: () => {} });
  const failing = new Set(channels.map(({ key }) => key));
  const { failed } = failRequests(
    client,
    (target, req) => target === RETRIEVE && hasKey(req, failing),
    error,
  );
  return { client, failing, failed };
};

const renderList = async (client: Synnax, channels: Pick<channel.Channel, "key">[]) =>
  await renderInTaskFormWithClient(<List />, {
    client,
    values: { config: { channels: toRows(channels) } },
  });

describe("the reads of the channels of a list", () => {
  it("should read every channel with one request", async () => {
    const channels = await createChannels(3);
    const client = createTestClient();
    const send = spyOnSend(client);
    await renderList(client, channels);
    for (const { name } of channels) await screen.findByText(name);
    const keys = new Set(channels.map(({ key }) => key));
    const reads = requestsTo(send, RETRIEVE).filter((req) => hasKey(req, keys));
    expect(reads).toHaveLength(1);
  });

  it("should show why the read failed in the line, tied to each name", async () => {
    const channels = await createChannels(2);
    const { client } = createFailingClient(new Error("the disk is gone"), channels);
    await renderList(client, channels);
    const line = await screen.findByText(
      "port0 channel: Could not read the channel. The disk is gone.",
    );
    expect(screen.getByText("(1 more error)")).toBeTruthy();
    const names = await screen.findAllByText("No channel");
    expect(names[0].getAttribute("aria-describedby")).toBe(line.id);
    expect(names[1].getAttribute("aria-describedby")).not.toBe(line.id);
  });

  it("should clear the error of a channel once the client holds it", async () => {
    const channels = await createChannels(2);
    const { client, failing, failed } = createFailingClient(
      new Error("the disk is gone"),
      channels,
    );
    await renderList(client, channels);
    await screen.findByText(
      "port0 channel: Could not read the channel. The disk is gone.",
    );
    // The request of the list, then the retry of the rows.
    await waitFor(() => expect(failed()).toBe(2));
    failing.delete(channels[0].key);
    await act(async () => await client.channels.retrieve(channels[0].key));
    await screen.findByText(channels[0].name);
    expect(
      await screen.findByText(
        "port1 channel: Could not read the channel. The disk is gone.",
      ),
    ).toBeTruthy();
    expect(screen.queryByText("(1 more error)")).toBeNull();
  });

  it("should read only the channel of a row that mounts after a failed read", async () => {
    const channels = await createChannels(2);
    const { client, failing, failed } = createFailingClient(
      new Error("the disk is gone"),
      channels,
    );
    const { form } = await renderList(client, channels);
    const { disabled } = path.config.channels["1"];
    await screen.findByText(/^port0 channel: /);
    // The request of the list, then the retry of the rows.
    await waitFor(() => expect(failed()).toBe(2));
    act(() => form.current?.set(disabled, true));
    failing.delete(channels[1].key);
    // The spy is the one of failRequests, so it also holds the calls so far.
    const send = spyOnSend(client).mockClear();
    act(() => form.current?.set(disabled, false));
    await screen.findByText(channels[1].name);
    expect(screen.getByText(/^port0 channel: /)).toBeTruthy();
    const keys = channels.map(({ key }) => key);
    const reads = requestsTo(send, RETRIEVE).filter((req) => hasKey(req, keys));
    expect(reads).toHaveLength(1);
    expect(hasKey(reads[0], [channels[0].key])).toBe(false);
  });

  it("should not call a channel that is gone a failed read", async () => {
    const channels = await createChannels(2);
    await author.channels.delete(channels[1].key);
    await renderList(createTestClient(), channels);
    await screen.findByText(channels[0].name);
    await screen.findByRole("img", { name: "Channel not found" });
    expect(screen.queryByText(/^port1 channel/)).toBeNull();
  });

  it("should read no channel for a row that has none", async () => {
    const [ch] = await createChannels(1);
    const client = createTestClient();
    await renderList(client, [ch, { key: 0 }]);
    await screen.findByText(ch.name);
    expect(await screen.findByText("New channel")).toBeTruthy();
    expect(screen.queryByText(/^port1 channel/)).toBeNull();
  });

  it("should show the error of the form in place of a failed read", async () => {
    const channels = await createChannels(1);
    const { client } = createFailingClient(new Error("the disk is gone"), channels);
    const { form } = await renderList(client, channels);
    await screen.findByText(
      "port0 channel: Could not read the channel. The disk is gone.",
    );
    act(() =>
      form.current?.setStatus(path.config.channels["0"].channel, {
        variant: "error",
        message: "Pick another channel",
      }),
    );
    await expectNameError("No channel", /^port0 channel: Pick another channel$/);
  });
});

describe("the read of the channel of a field", () => {
  it.each([
    [
      "ChannelNameField",
      (key: channel.Key) => (
        <Task.ChannelNameField channel={key} path={path.config.channel} />
      ),
    ],
    [
      "ChannelField",
      () => (
        <Task.ChannelField
          path={path.config.channel}
          namePath={path.config.channels["0"].name}
        />
      ),
    ],
  ])("should show why it failed under a %s", async (_, field) => {
    // The channel select prints the failure of its own read.
    vi.spyOn(console, "error").mockImplementation(() => {});
    const [ch] = await createChannels(1);
    const { client } = createFailingClient(new Error("the disk is gone"), [ch]);
    await renderInTaskFormWithClient(field(ch.key), {
      client,
      values: { config: { channel: ch.key, channels: toRows([ch]) } },
    });
    expect(
      await screen.findByText("Could not read the channel. The disk is gone."),
    ).toBeTruthy();
  });

  it("should show nothing under a channel that is gone", async () => {
    const [ch] = await createChannels(1);
    const { client } = createFailingClient(new NotFoundError("no such channel"), [ch]);
    await renderInTaskFormWithClient(
      <Task.ChannelNameField channel={ch.key} path={path.config.channel} />,
      { client },
    );
    await waitFor(() =>
      expect(screen.getByRole("img", { name: "Channel not found" })).toBeTruthy(),
    );
    expect(screen.queryByText(/no such channel/i)).toBeNull();
  });
});
