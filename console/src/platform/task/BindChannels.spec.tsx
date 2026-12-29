// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, waitFor } from "@testing-library/react";
import { useEffect } from "react";
import { describe, expect, it } from "vitest";

import { Task } from "@/platform/task";
import { type FormRef, renderInTaskFormWithClient } from "@/platform/task/testutil";

const client = createTestClient();

const createChannel = async () =>
  (
    await client.channels.create({
      name: uniqueName("bind"),
      dataType: "float32",
      virtual: true,
    })
  ).key;

interface Entry {
  key: string;
  port: number;
  channel: number;
}

const CHANNELS = deep.path<{ config: { channels: Entry[] } }>().config.channels;

const MAPPED: Record<number, number> = {
  1: await createChannel(),
  3: await createChannel(),
};

/** Resolves like a device that maps ports 1 and 3 and nothing else. */
const resolveMapped = ({ port }: Entry) => ({ channel: MAPPED[port] ?? 0 });

const channelOf = (form: FormRef, key: string) =>
  form.current?.get(CHANNELS[key].channel).value;

const render = async (
  entries: Entry[],
  resolve: (entry: Entry) => Partial<Entry> | null,
  mode?: "preview",
) =>
  await renderInTaskFormWithClient(
    <Task.BindChannels<Entry> path={CHANNELS} resolve={resolve} />,
    {
      client,
      values: { config: { channels: entries } },
      mode,
    },
  );

describe("BindChannels", () => {
  it("should bind an entry to the channel the device maps for its port", async () => {
    const { form } = await render([{ key: "a", port: 1, channel: 0 }], resolveMapped);
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
  });

  it("should not bind a channel the Core no longer holds", async () => {
    const gone = await createChannel();
    await client.channels.delete(gone);
    const { form } = await render(
      [
        { key: "a", port: 1, channel: 0 },
        { key: "b", port: 2, channel: 0 },
      ],
      ({ port }) => ({ channel: port === 1 ? MAPPED[1] : gone }),
    );
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
    expect(channelOf(form, "b")).toBe(0);
  });

  it("should leave every entry alone while the device is unknown", async () => {
    const { form } = await render([{ key: "a", port: 1, channel: 7 }], () => null);
    await act(async () => {});
    expect(channelOf(form, "a")).toBe(7);
  });

  it("should not unbind an entry the device has not mapped yet", async () => {
    const { form } = await render([{ key: "a", port: 2, channel: 7 }], resolveMapped);
    await act(async () => {});
    expect(channelOf(form, "a")).toBe(7);
  });

  it("should move an entry to the channel its new port maps", async () => {
    const { form } = await render([{ key: "a", port: 1, channel: 0 }], resolveMapped);
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
    act(() => form.current?.set(CHANNELS.a.port, 3));
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[3]));
  });

  it("should let go of the raw channel of an entry that binds another channel", async () => {
    interface RawEntry extends Entry {
      raw?: { channel: number };
    }
    const entries = deep.path<{ config: { channels: RawEntry[] } }>().config.channels;
    const { form } = await renderInTaskFormWithClient(
      <Task.BindChannels<RawEntry> path={entries} resolve={resolveMapped} />,
      {
        client,
        values: {
          config: {
            channels: [
              { key: "a", port: 1, channel: MAPPED[1], raw: { channel: 5 } },
              { key: "b", port: 3, channel: MAPPED[1], raw: { channel: 6 } },
              { key: "c", port: 3, channel: MAPPED[1] },
            ],
          },
        },
      },
    );
    await waitFor(() => expect(channelOf(form, "b")).toBe(MAPPED[3]));
    const rawOf = (key: string) =>
      form.current?.get(entries[key].raw, { optional: true })?.value;
    expect(rawOf("a")).toEqual({ channel: 5 });
    expect(rawOf("b")).toEqual({ channel: 0 });
    expect(rawOf("c")).toBeUndefined();
  });

  it("should unbind an entry moved to a port the device maps nothing for", async () => {
    const { form } = await render([{ key: "a", port: 1, channel: 0 }], resolveMapped);
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
    act(() => form.current?.set(CHANNELS.a.port, 2));
    await waitFor(() => expect(channelOf(form, "a")).toBe(0));
  });

  it("should remove an optional binding the device unmaps", async () => {
    const { form } = await renderInTaskFormWithClient(
      <Task.BindChannels<Entry>
        path={CHANNELS}
        resolve={resolveMapped}
        bindingsOptional
      />,
      { client, values: { config: { channels: [{ key: "a", port: 1, channel: 0 }] } } },
    );
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
    act(() => form.current?.set(CHANNELS.a.port, 2));
    await waitFor(() =>
      expect(form.current?.get(CHANNELS.a).value).not.toHaveProperty("channel"),
    );
  });

  it("should bind a channel nested in an object with the zero rule at the leaf", async () => {
    interface Nested {
      key: string;
      port: number;
      channel: { channel: number; name: string };
    }
    const nested = deep.path<{ config: { channels: Nested[] } }>().config.channels;
    const resolve = ({ port, channel }: Nested) => ({
      channel: { ...channel, channel: port === 1 ? MAPPED[1] : 0 },
    });
    const { form } = await renderInTaskFormWithClient(
      <Task.BindChannels<Nested> path={nested} resolve={resolve} />,
      {
        client,
        values: {
          config: {
            channels: [
              { key: "a", port: 1, channel: { channel: 0, name: "n" } },
              { key: "b", port: 2, channel: { channel: 7, name: "m" } },
            ],
          },
        },
      },
    );
    const leaf = (key: string) => form.current?.get(nested[key].channel.channel).value;
    await waitFor(() => expect(leaf("a")).toBe(MAPPED[1]));
    expect(leaf("b")).toBe(7);
    act(() => form.current?.set(nested.a.port, 2));
    await waitFor(() => expect(leaf("a")).toBe(0));
    expect(form.current?.get(nested.a.channel.name).value).toBe("n");
  });

  it("should bind a union member of another variant whole, unless its channel is missing", async () => {
    type Command = { type: "none" } | { type: "channel"; channel: number };
    interface Target {
      key: string;
      port: number;
      command: Command;
    }
    const targets = deep.path<{ config: { channels: Target[] } }>().config.channels;
    const gone = await createChannel();
    await client.channels.delete(gone);
    const resolve = ({ port }: Target): Partial<Target> => ({
      command: { type: "channel", channel: port === 1 ? MAPPED[1] : gone },
    });
    const { form } = await renderInTaskFormWithClient(
      <Task.BindChannels<Target> path={targets} resolve={resolve} />,
      {
        client,
        values: {
          config: {
            channels: [
              { key: "a", port: 1, command: { type: "none" } },
              { key: "b", port: 2, command: { type: "none" } },
            ],
          },
        },
      },
    );
    const command = (key: string) => form.current?.get(targets[key].command).value;
    await waitFor(() =>
      expect(command("a")).toEqual({ type: "channel", channel: MAPPED[1] }),
    );
    expect(command("b")).toEqual({ type: "none" });
  });

  it("should keep an edit that lands between its render and its write", async () => {
    const Edit = (): null => {
      const { set } = Form.useContext();
      useEffect(() => set(CHANNELS.b.channel, 9), [set]);
      return null;
    };
    const { form } = await renderInTaskFormWithClient(
      <>
        <Edit />
        <Task.BindChannels<Entry> path={CHANNELS} resolve={resolveMapped} />
      </>,
      {
        client,
        values: {
          config: {
            channels: [
              { key: "a", port: 1, channel: 0 },
              { key: "b", port: 2, channel: 7 },
            ],
          },
        },
      },
    );
    await waitFor(() => expect(channelOf(form, "a")).toBe(MAPPED[1]));
    expect(channelOf(form, "b")).toBe(9);
  });

  it("should leave a preview form alone", async () => {
    const { form } = await render(
      [{ key: "a", port: 1, channel: 0 }],
      resolveMapped,
      "preview",
    );
    await act(async () => {});
    expect(channelOf(form, "a")).toBe(0);
  });
});
