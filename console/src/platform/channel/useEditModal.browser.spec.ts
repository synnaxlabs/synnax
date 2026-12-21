// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/platform/channel";
import {
  createTestCalculatedChannel,
  createTestIndexedPair,
} from "@/platform/channel/testutil";
import {
  findButton,
  pressEscape,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { resizePage } from "@/testutil";

const client = createTestClient();

const createChannel = async (description = ""): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    description,
  });

const openModal = async (ch: channel.Channel): Promise<HTMLTextAreaElement> => {
  await renderModalOpener(Channel.useEditModal, [{ payload: ch.payload }], { client });
  const input = await screen.findByRole("textbox", { name: "Description" });
  if (!(input instanceof HTMLTextAreaElement)) throw new Error("not a text area");
  return input;
};

const type = (input: HTMLTextAreaElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
};

const readDescription = async (key: channel.Key): Promise<string> =>
  (await client.channels.retrieve(key)).description;

describe("useEditModal", () => {
  it("should open with the description the channel holds", async () => {
    const ch = await createChannel("Pressure at the inlet");
    const input = await openModal(ch);
    expect(input.value).toBe("Pressure at the inlet");
  });

  it("should save the description without its outer white space and close", async () => {
    const ch = await createChannel();
    const input = await openModal(ch);
    type(input, "  Pressure at the inlet\n");
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    await waitFor(async () =>
      expect(await readDescription(ch.key)).toBe("Pressure at the inlet"),
    );
    await waitFor(() =>
      expect(screen.queryByRole("textbox", { name: "Description" })).toBeNull(),
    );
  });

  it("should save with the submit key", async () => {
    const ch = await createChannel();
    const input = await openModal(ch);
    type(input, "Pump outlet");
    input.focus();
    await act(async () => pressSubmit());
    await waitFor(async () =>
      expect(await readDescription(ch.key)).toBe("Pump outlet"),
    );
  });

  it("should remove the description when the field is cleared", async () => {
    const ch = await createChannel("Old text");
    const input = await openModal(ch);
    type(input, "   ");
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    await waitFor(async () => expect(await readDescription(ch.key)).toBe(""));
  });

  it("should close on Escape and keep the stored description", async () => {
    const ch = await createChannel("Kept");
    const input = await openModal(ch);
    type(input, "Discarded");
    input.focus();
    await pressEscape();
    await waitFor(() =>
      expect(screen.queryByRole("textbox", { name: "Description" })).toBeNull(),
    );
    expect(await readDescription(ch.key)).toBe("Kept");
  });

  it("should wrap a long description and keep the width of the dialog", async () => {
    await resizePage(1440, 900);
    const ch = await createChannel();
    const input = await openModal(ch);
    const width = input.getBoundingClientRect().width;
    type(input, "a".repeat(1000));
    await waitFor(() => expect(input.value).toHaveLength(1000));
    expect(input.getBoundingClientRect().width).toBe(width);
    expect(input.scrollWidth).toBe(input.clientWidth);
  });

  it("should grow with its text, then scroll past the cap", async () => {
    await resizePage(1440, 900);
    const input = await openModal(await createChannel());
    const height = (): number => input.getBoundingClientRect().height;
    const lines = (count: number): string =>
      Array.from({ length: count }, (_, i) => `Line ${i}`).join("\n");
    const empty = height();
    type(input, lines(12));
    await waitFor(() => expect(height()).toBeGreaterThan(empty));
    type(input, lines(100));
    await waitFor(() => expect(input.scrollHeight).toBeGreaterThan(input.clientHeight));
    const capped = height();
    type(input, lines(200));
    await waitFor(() => expect(input.value).toBe(lines(200)));
    expect(height()).toBe(capped);
  });

  it("should refuse a description past the cap at its field and save nothing", async () => {
    const ch = await createChannel("Kept");
    const input = await openModal(ch);
    type(input, "a".repeat(1025));
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    expect(
      screen.getByText("Description must be at most 1024 characters long"),
    ).toBeTruthy();
    expect(input.isConnected).toBe(true);
    expect(await readDescription(ch.key)).toBe("Kept");
  });

  it("should keep the cap error in view in the smallest window", async () => {
    await resizePage(625, 425);
    const ch = await createChannel();
    const input = await openModal(ch);
    type(input, "a".repeat(1025));
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    const error = screen.getByText("Description must be at most 1024 characters long");
    expect(error.getBoundingClientRect().bottom).toBeLessThanOrEqual(
      findButton("Save").getBoundingClientRect().top,
    );
  });

  it("should keep the data type note in view in the smallest window", async () => {
    await resizePage(625, 425);
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    });
    type(await openModal(ch), "Line\n".repeat(100));
    const note = screen.getByText("An index channel always holds timestamps.");
    expect(note.getBoundingClientRect().bottom).toBeLessThanOrEqual(
      findButton("Save").getBoundingClientRect().top,
    );
  });

  it("should keep the typed text and show the failure when the save fails", async () => {
    const ch = await createChannel();
    const input = await openModal(ch);
    await client.channels.delete(ch.key);
    type(input, "Lost channel");
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    await screen.findByText(/Failed to update/);
    expect(input.isConnected).toBe(true);
    expect(input.value).toBe("Lost channel");
  });

  describe("data type", () => {
    const trigger = (name: string) =>
      screen.getByRole("button", { name: `Data type ${name}` });

    it("should say that a stored channel keeps the type of its samples", async () => {
      const { data } = await createTestIndexedPair(client);
      await openModal(data);
      fireEvent.click(trigger("float64"));
      fireEvent.click(await screen.findByText("float32"));
      expect(
        await screen.findByText(
          "Stored samples keep their data type. A running task writes the new type after its next deploy.",
        ),
      ).toBeTruthy();
    });

    it("should save a new data type and leave the description", async () => {
      const ch = await createChannel("Kept");
      await openModal(ch);
      fireEvent.click(trigger("float32"));
      fireEvent.click(await screen.findByText("float64"));
      // A virtual channel stores no samples, so the note names none.
      await screen.findByText(
        "A running task writes the new type after its next deploy.",
      );
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored.dataType.equals(DataType.FLOAT64)).toBe(true);
        expect(stored.description).toBe("Kept");
      });
    });

    it("should lock the data type of an index channel and say why", async () => {
      const ch = await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      await openModal(ch);
      expect(trigger("Timestamp").getAttribute("aria-disabled")).toBe("true");
      expect(
        screen.getByText("An index channel always holds timestamps."),
      ).toBeTruthy();
    });

    it("should lock the data type of a calculated channel and say why", async () => {
      const ch = await createTestCalculatedChannel(client);
      await openModal(ch);
      expect(trigger("int64").getAttribute("aria-disabled")).toBe("true");
      expect(screen.getByText("The calculation sets the data type.")).toBeTruthy();
    });

    it("should lock the data type of a calculated channel whose calculation the user cannot read", async () => {
      const { key } = await createTestCalculatedChannel(client);
      const userClient = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve", "update"],
      });
      const ch = await userClient.channels.retrieve(key);
      expect(channel.isCalculationReadable(ch.payload)).toBe(false);
      await openModal(ch);
      expect(trigger("int64").getAttribute("aria-disabled")).toBe("true");
      expect(screen.getByText("The calculation sets the data type.")).toBeTruthy();
    });
  });
});
