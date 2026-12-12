// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type group, type Synnax } from "@synnaxlabs/client";
import { createTestClient, newCalculatedChannel } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Channel } from "@/platform/channel";
import {
  findButton,
  getSwitch,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { getInputItem, MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

/** @returns the expression of the calculation that writes the channel. */
const expressionOf = async (
  from: Synnax,
  ch: channel.Key | string,
): Promise<string> => {
  const { payload } = await from.channels.retrieve(ch);
  if (payload.calculation == null) throw new Error("the channel has no calculation");
  return (await from.calculations.retrieve({ key: payload.calculation })).expression;
};

const openModal = async (
  params?: Channel.CalculatedModalParams,
  analytics?: Analytics.Sink,
): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(Channel.useCalculatedModal, [params ?? {}], {
    client,
    analytics,
  });
  await screen.findByPlaceholderText("Channel name");
  // The expression editor suspends until Monaco loads, and Monaco draws its text layer
  // after the editor mounts. A suspension during the synchronous act of a later
  // fireEvent fails the test.
  await waitFor(
    () => expect(document.querySelector(".pluto-editor .view-lines")).not.toBeNull(),
    { timeout: MONACO_TIMEOUT },
  );
  return handle;
};

// Create more clears the name before Monaco clears the expression, so a spec that
// types again waits for both.
const expectCleared = (): void => {
  expect(screen.getByPlaceholderText<HTMLInputElement>("Channel name").value).toBe("");
  expect(document.querySelector(".pluto-editor .view-lines")?.textContent).toBe("");
};

describe("useCalculatedModal", { timeout: MONACO_TIMEOUT }, () => {
  describe("operation selection", () => {
    it("should hide the window and reset-channel fields for the none operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Derivative")).toBeTruthy());
      expect(screen.queryByText("Window")).toBeNull();
      expect(screen.queryByText("Reset channel")).toBeNull();
    });

    it("should hide the window and reset-channel fields for the derivative operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Window")).toBeTruthy());
      fireEvent.click(screen.getByText("Derivative"));
      await waitFor(() => expect(screen.queryByText("Window")).toBeNull());
      expect(screen.queryByText("Reset channel")).toBeNull();
    });

    it("should show the window and reset-channel fields when switching to a windowed operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Window")).toBeTruthy());
      expect(screen.getByText("Reset channel")).toBeTruthy();
    });
  });

  describe("reset channel picker", () => {
    it("should list boolean channels and exclude other data types", async () => {
      const base = uniqueName("reset");
      await client.channels.create({
        name: `${base}_bool`,
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      await client.channels.create({
        name: `${base}_u8`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Reset channel")).toBeTruthy());
      fireEvent.click(screen.getByText("Select channel"));
      fireEvent.change(await screen.findByPlaceholderText("Search channels..."), {
        target: { value: base },
      });
      await screen.findByText(`${base}_bool`);
      expect(screen.queryByText(`${base}_u8`)).toBeNull();
    });
  });

  describe("validation", () => {
    it("should keep the modal open and show errors when the name and expression are empty", async () => {
      await openModal();
      await expect
        .poll(() => findButton("Create").className.includes("disabled"))
        .toBe(false);
      fireEvent.click(findButton("Create"));
      await expect.poll(() => screen.queryByText("Name is required")).toBeTruthy();
      expect(
        screen.getByText("Expression must contain a return statement"),
      ).toBeTruthy();
      expect(screen.getByPlaceholderText("Channel name")).toBeTruthy();
    });
  });

  describe("create more", () => {
    it("should keep the modal open and reset the form when create more is enabled", async () => {
      await openModal();
      const name = uniqueName("calc_more");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("return 1");
      fireEvent.click(getSwitch("Create more"));
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await waitFor(async () => {
        expect(await expressionOf(client, name)).toBe("return 1");
      });
      await waitFor(() => expectCleared());
    });

    it("should focus the name field after a create from the editor", async () => {
      await openModal();
      const name = uniqueName("calc_focus");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      fireEvent.click(getSwitch("Create more"));
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("return 1");
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await waitFor(async () => {
        expect(await expressionOf(client, name)).toBe("return 1");
      });
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByPlaceholderText("Channel name"),
        ),
      );
    });

    it("should not offer create more when editing a channel", async () => {
      const ch = await newCalculatedChannel(client, "return 2", uniqueName("calc"));
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(ch.name),
      );
      expect(screen.queryByText("Create more")).toBeNull();
    });
  });

  describe("edit mode", () => {
    it("should prefill the form from the existing channel and persist edits on save", async () => {
      const name = uniqueName("calc");
      const ch = await newCalculatedChannel(client, "return 2", name);
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(name),
      );
      const next = uniqueName("calc_renamed");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: next },
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(async () => {
        const updated = await client.channels.retrieve(ch.key);
        expect(updated.name).toBe(next);
        expect(await expressionOf(client, ch.key)).toBe("return 2");
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
    });

    it("should show the stored expression when the Core changed it during the edit", async () => {
      const ch = await newCalculatedChannel(client, "return 2", uniqueName("calc"));
      const key = ch.payload.calculation;
      if (key == null) throw new Error("the test user cannot retrieve the calculation");
      await openModal({ channelKey: ch.key });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      const text = () => editor.textContent.replaceAll("\u00a0", " ");
      await waitFor(() => expect(text()).toBe("return 2"));
      await userEvent.click(editor);
      await userEvent.keyboard("{End} + 1");
      await createTestClient().calculations.setExpression(key, "return 5");
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(() => expect(text()).toBe("return 5"));
      expect(screen.getByPlaceholderText("Channel name")).not.toBeNull();
      expect(await expressionOf(createTestClient(), ch.key)).toBe("return 5");
    });

    it("should refuse a save when another client renamed an input during the edit", async () => {
      const input = await client.channels.create({
        name: uniqueName("calc_in"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${input.name} * 2`,
      });
      await openModal({ channelKey: ch.key });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      const text = () => editor.textContent.replaceAll("\u00a0", " ");
      await waitFor(() => expect(text()).toBe(`return ${input.name} * 2`));
      await userEvent.click(editor);
      await userEvent.keyboard("{End} + 1");
      await waitFor(() => expect(text()).toBe(`return ${input.name} * 2 + 1`));
      const renamed = uniqueName("calc_in_renamed");
      await createTestClient().channels.rename(input.key, renamed);
      await waitFor(async () => {
        const stored = await createTestClient().channels.retrieve(ch.key);
        expect(stored.expression).toBe(`return ${renamed} * 2`);
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(() => expect(text()).toBe(`return ${renamed} * 2`));
      const stored = await createTestClient().channels.retrieve(ch.key);
      expect(stored.expression).toBe(`return ${renamed} * 2`);
    });

    it("should show a Core change to an untouched expression in the editor", async () => {
      const ch = await newCalculatedChannel(client, "return 2", uniqueName("calc"));
      const key = ch.payload.calculation;
      if (key == null) throw new Error("the test user cannot retrieve the calculation");
      await openModal({ channelKey: ch.key });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      const text = () => editor.textContent.replaceAll("\u00a0", " ");
      await waitFor(() => expect(text()).toBe("return 2"));
      await createTestClient().calculations.setExpression(key, "return 5");
      await waitFor(() => expect(text()).toBe("return 5"));
    });

    it("should not report an edited channel as created", async () => {
      const ch = await newCalculatedChannel(client, "return 2", uniqueName("calc"));
      const analytics = createTestSink();
      await openModal({ channelKey: ch.key }, analytics);
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(ch.name),
      );
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: uniqueName("calc_renamed") },
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      expect(analytics.capture).not.toHaveBeenCalled();
    });
  });

  describe("folders", () => {
    const createFolder = async (): Promise<group.Group> =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    const fill = async (name: string): Promise<void> => {
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("return 1");
    };

    const clickCreate = async (): Promise<void> => {
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
    };

    /** @returns the folder of the channel of the name, wherever the channel is. */
    const folderOf = async (name: string): Promise<group.Key | undefined> => {
      const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
      return ch.group;
    };

    it("should create the channel in the folder that opens the modal", async () => {
      const folder = await createFolder();
      await openModal({ group: folder.key });
      expect(await screen.findByText(folder.name)).toBeTruthy();
      const name = uniqueName("calc_folder");
      await fill(name);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(name)).toEqual(folder.key));
    });

    it("should create the channel with its description", async () => {
      await openModal({ group: (await createFolder()).key });
      const name = uniqueName("calc_description");
      await fill(name);
      fireEvent.change(screen.getByRole("textbox", { name: "Description" }), {
        target: { value: "  Twice the source\n" },
      });
      await clickCreate();
      await waitFor(async () => {
        const [ch] = await client.channels.retrieve({ where: { name: { eq: name } } });
        expect(ch.description).toBe("Twice the source");
      });
    });

    it("should put each field one field gap below the field above it", async () => {
      await openModal({ group: (await createFolder()).key });
      const folder = getInputItem("Folder").getBoundingClientRect();
      const expression = getInputItem("Expression").getBoundingClientRect();
      const operation = getInputItem("Operation").getBoundingClientRect();
      // A field's help text fills the gap below it, so each field ends where the next
      // one starts.
      expect(expression.top).toBeCloseTo(folder.bottom, 0);
      expect(operation.top).toBeCloseTo(expression.bottom, 0);
    });

    it("should keep the folder for the next channel when create more is enabled", async () => {
      const folder = await createFolder();
      await openModal({ group: folder.key });
      fireEvent.click(getSwitch("Create more"));
      const first = uniqueName("calc_folder");
      await fill(first);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(first)).toEqual(folder.key));
      await waitFor(() => expectCleared());
      const second = uniqueName("calc_folder");
      await fill(second);
      await clickCreate();
      await waitFor(async () => expect(await folderOf(second)).toEqual(folder.key));
    });

    it("should not offer a folder when editing a channel", async () => {
      const ch = await newCalculatedChannel(client, "return 2", uniqueName("calc"));
      await openModal({ channelKey: ch.key });
      expect(await screen.findByDisplayValue(ch.name)).toBeTruthy();
      expect(screen.queryByText("Folder")).toBeNull();
    });
  });
});
