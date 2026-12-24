// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, PathError } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Channel } from "@/platform/channel";
import { createTestCalculatedChannel } from "@/platform/channel/testutil";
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

  it("should show the data type of a video channel", async () => {
    const ch = await client.channels.create({
      name: uniqueName("ch"),
      dataType: DataType.VIDEO,
      virtual: true,
    });
    await openModal(ch);
    expect(await screen.findByText("Video")).toBeTruthy();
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
    const ch = await createTestCalculatedChannel(client);
    type(await openModal(ch), "Line\n".repeat(100));
    const note = screen.getByText("The calculation sets the data type.");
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

  describe("name", () => {
    const openName = async (
      ch: channel.Channel,
      user = client,
    ): Promise<HTMLInputElement> => {
      await renderModalOpener(Channel.useEditModal, [{ payload: ch.payload }], {
        client: user,
      });
      const input = await screen.findByRole("textbox", { name: "Channel name" });
      if (!(input instanceof HTMLInputElement)) throw new Error("not an input");
      return input;
    };

    const save = async (name: string): Promise<void> => {
      fireEvent.change(screen.getByRole("textbox", { name: "Channel name" }), {
        target: { value: name },
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
    };

    const readName = async (key: channel.Key): Promise<string> =>
      (await createTestClient().channels.retrieve(key)).name;

    const waitForClose = async (): Promise<void> =>
      await waitFor(() =>
        expect(screen.queryByRole("textbox", { name: "Channel name" })).toBeNull(),
      );

    it("should open on the name and rename with no plan when nothing else changes", async () => {
      const ch = await createChannel("Kept");
      const input = await openName(ch);
      expect(input.value).toBe(ch.name);
      expect(document.activeElement).toBe(input);
      const name = uniqueName("renamed");
      await save(name);
      await waitForClose();
      expect(await readName(ch.key)).toBe(name);
      expect(await readDescription(ch.key)).toBe("Kept");
    });

    it("should refuse an empty name at its field", async () => {
      const ch = await createChannel();
      const input = await openName(ch);
      await save("");
      expect(screen.getByText("Name is required")).toBeTruthy();
      expect(input.isConnected).toBe(true);
      expect(await readName(ch.key)).toBe(ch.name);
    });

    it("should save a name that Arc writes in quotes", async () => {
      const ch = await createChannel();
      await openName(ch);
      const name = `${uniqueName("tank")} pressure-01`;
      await save(name);
      await waitForClose();
      expect(await readName(ch.key)).toBe(name);
    });

    it("should show a name with a dot as refused at its field", async () => {
      const ch = await createChannel();
      const input = await openName(ch);
      await save("tank.pressure");
      const shown =
        "Name 'tank.pressure' must hold a visible character, and no '.' or " +
        "invisible character";
      expect(await screen.findByText(shown)).toBeTruthy();
      expect(input.isConnected).toBe(true);
      expect(await readName(ch.key)).toBe(ch.name);
    });

    it("should show a taken name at its field, in the words of a new channel", async () => {
      const taken = await createChannel();
      const ch = await createChannel();
      const refused: unknown = await client.channels
        .create({ name: taken.name, dataType: DataType.FLOAT32, virtual: true })
        .catch((e: unknown) => e);
      if (!PathError.matchExact(refused)) throw new Error("the create passed");
      const input = await openName(ch);
      findButton("Save").focus();
      await save(taken.name);
      const shown = `A channel named ${taken.name} already exists`;
      expect(shown.toLowerCase()).toBe(refused.error.message.toLowerCase());
      expect(await screen.findByText(shown)).toBeTruthy();
      expect(screen.queryByText("Failed to rename channel")).toBeNull();
      expect(input.value).toBe(taken.name);
      await waitFor(() => expect(document.activeElement).toBe(input));
      expect(await readName(ch.key)).toBe(ch.name);
    });

    it("should show what a rename touches, and change nothing when it is cancelled", async () => {
      const ch = await createChannel();
      const calc = await newCalculatedChannel(
        client,
        `return ${ch.name} * 2`,
        uniqueName("calc"),
      );
      const input = await openName(ch);
      const name = uniqueName("renamed");
      await save(name);
      await screen.findByText(`Rename channel ${ch.name} to ${name}`);
      expect(await screen.findByText(calc.name)).toBeTruthy();
      const plan = screen
        .getByText(`Rename channel ${ch.name} to ${name}`)
        .closest("dialog");
      if (plan == null) throw new Error("plan dialog not found");
      await act(async () => {
        fireEvent.click(within(plan).getByText("Cancel"));
      });
      await waitFor(() =>
        expect(screen.queryByText(`Rename channel ${ch.name} to ${name}`)).toBeNull(),
      );
      expect(input.value).toBe(name);
      expect(await readName(ch.key)).toBe(ch.name);
    });

    const retype = async (from: string, to: string): Promise<void> => {
      fireEvent.click(screen.getByRole("button", { name: `Data type ${from}` }));
      fireEvent.click(await screen.findByText(to));
    };

    it("should save a new name, description, and data type together", async () => {
      const ch = await createChannel("Old text");
      await openName(ch);
      type(await screen.findByRole("textbox", { name: "Description" }), "New text");
      await retype("float32", "float64");
      const name = uniqueName("renamed");
      await save(name);
      await waitForClose();
      const stored = await createTestClient().channels.retrieve(ch.key);
      expect(stored.name).toBe(name);
      expect(stored.description).toBe("New text");
      expect(stored.dataType.equals(DataType.FLOAT64)).toBe(true);
    });

    it("should refuse a taken name before a plan opens", async () => {
      const taken = await createChannel();
      const ch = await createChannel();
      // A plan of the rename lists the calculation, since its expression names ch.
      const calc = uniqueName("calc");
      await newCalculatedChannel(client, `return ${ch.name} * 2`, calc);
      const input = await openName(ch);
      let planned = false;
      const observer = new MutationObserver(() => {
        planned ||= screen.queryByText(calc) != null;
      });
      observer.observe(document.body, { childList: true, subtree: true });
      await save(taken.name);
      await screen.findByText(`A channel named ${taken.name} already exists`);
      observer.disconnect();
      expect(planned).toBe(false);
      await waitFor(() => expect(document.activeElement).toBe(input));
      expect(await readName(ch.key)).toBe(ch.name);
    });

    it("should name the new data type in the plan of a rename", async () => {
      const ch = await createChannel();
      await newCalculatedChannel(client, `return ${ch.name} * 2`, uniqueName("calc"));
      await openName(ch);
      await retype("float32", "float64");
      await save(uniqueName("renamed"));
      expect(
        await screen.findByText(
          /^Renames the channel, and changes its data type to float64\./,
        ),
      ).toBeTruthy();
    });

    it("should save nothing when the name of an edit with a new data type is taken", async () => {
      const taken = await createChannel();
      const ch = await createChannel("Kept");
      await openName(ch);
      await retype("float32", "float64");
      await save(taken.name);
      await screen.findByText(`A channel named ${taken.name} already exists`);
      const stored = await createTestClient().channels.retrieve(ch.key);
      expect(stored.name).toBe(ch.name);
      expect(stored.dataType.equals(DataType.FLOAT32)).toBe(true);
    });

    it("should say why when the user may not rename the channel", async () => {
      const ch = await createChannel();
      const user = await createTestClientWithPolicy(client, {
        name: "test",
        objects: [channel.resourceID(0)],
        actions: ["retrieve"],
      });
      await openName(ch, user);
      await save(uniqueName("renamed"));
      expect(await screen.findByText(`Cannot rename channel ${ch.name}`)).toBeTruthy();
      expect(await readName(ch.key)).toBe(ch.name);
    });
  });

  describe("data type", () => {
    const trigger = (name: string) =>
      screen.getByRole("button", { name: `Data type ${name}` });

    it("should say that a stored channel keeps the type of its samples", async () => {
      const ch = await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT64,
      });
      await openModal(ch);
      fireEvent.click(trigger("float64"));
      fireEvent.click(await screen.findByText("float32"));
      expect(
        await screen.findByText(
          "Stored samples keep their data type. A running task writes the new type after its next deploy. A running automation reads and writes the old type until its next deploy.",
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
        "A running task writes the new type after its next deploy. A running automation reads and writes the old type until its next deploy.",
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

    it("should change a virtual channel to video", async () => {
      const ch = await createChannel();
      await openModal(ch);
      fireEvent.click(trigger("float32"));
      fireEvent.click(await screen.findByText("Video"));
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(async () => {
        const stored = await client.channels.retrieve(ch.key);
        expect(stored.dataType.equals(DataType.VIDEO)).toBe(true);
      });
    });

    it("should not offer video for a stored channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("ch"),
        dataType: DataType.FLOAT32,
      });
      await openModal(ch);
      fireEvent.click(trigger("float32"));
      await screen.findByText("Timestamp");
      expect(screen.queryByText("Video")).toBeNull();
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
