// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { createTestClient, newVirtualChannel } from "@synnaxlabs/client/testutil";
import { DataType, id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

// One character to the Core, two UTF-16 units to JavaScript.
const EMOJI = "\u{1F600}";

const setDescription = async (key: channel.Key, value: string) =>
  await client.channels.dispatch(key, channel.set({ path: ["description"], value }));

describe("Check: a channel description", () => {
  describe("cap", () => {
    it("should be 1,024 characters of multi-byte text in the Core", async () => {
      const ch = await newVirtualChannel(client);
      await setDescription(ch.key, EMOJI.repeat(1024));
      expect((await client.channels.retrieve(ch.key)).description).toEqual(
        EMOJI.repeat(1024),
      );
      await expect(setDescription(ch.key, EMOJI.repeat(1025))).rejects.toThrow(
        "must be at most 1024 characters long",
      );
    });

    it("should hold the same text in the Console as in the Core", () => {
      expect(Channel.descriptionZ.safeParse(EMOJI.repeat(1024)).success).toBe(true);
      expect(Channel.descriptionZ.safeParse(EMOJI.repeat(1025)).success).toBe(false);
    });

    it("should save 1,024 multi-byte characters from the editor", async () => {
      const ch = await newVirtualChannel(client);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: ch.key,
          description: EMOJI.repeat(1024),
        });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(ch.key)).description).toEqual(
        EMOJI.repeat(1024),
      );
    });
  });

  describe("trim", () => {
    const AT_CAP = "a".repeat(1024);

    it("should save text at the cap with white space after it", async () => {
      const ch = await newVirtualChannel(client);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: `${AT_CAP}\n` });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(ch.key)).description).toEqual(AT_CAP);
    });

    const create = async (description: string): Promise<string> => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });
      await waitFor(() => expect(result.current).not.toBeNull());
      const name = id.create();
      act(() => {
        result.current.form.set(Channel.formPath.name, name);
        result.current.form.set(Channel.formPath.virtual, true);
        result.current.form.set(Channel.formPath.dataType, DataType.FLOAT32.toString());
        result.current.form.set(Channel.formPath.description, description);
      });
      let saved = false;
      await act(async () => {
        saved = await result.current.saveAsync();
      });
      expect(
        saved,
        result.current.form.get(Channel.formPath.description).status.message,
      ).toBe(true);
      return (await client.channels.retrieve(name)).description;
    };

    it("should create a channel with its description trimmed", async () => {
      expect(await create("short\n")).toEqual("short");
    });

    it("should create a channel whose description fits once trimmed", async () => {
      expect(await create(`${AT_CAP}\n`)).toEqual(AT_CAP);
    });

    it("should clear a description to empty", async () => {
      const ch = await newVirtualChannel(client);
      await setDescription(ch.key, "old");
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: "  \n " });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(ch.key)).description).toEqual("");
    });
  });
});
