// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  type channel,
  DataType,
  type group,
  query,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Channel } from "@/platform/channel";
import {
  createTestCalculatedChannel,
  getExpressionEditorURI,
} from "@/platform/channel/testutil";
import {
  findButton,
  findLastButton,
  getSwitch,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import {
  findDialogTriggerByText,
  getInputItem,
  MONACO_TIMEOUT,
  pickOption,
} from "@/testutil";

const client = createTestClient();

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

const pressSave = async (): Promise<void> => {
  await act(async () => {
    fireEvent.click(findButton("Save"));
  });
};

/** Presses Rename in the change dialog once the dialog enables it. */
const pressRename = async (): Promise<void> => {
  await waitFor(() =>
    expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
  );
  fireEvent.click(findLastButton("Rename"));
};

/** Appends " + 1" to the expression in the open editor. */
const appendToExpression = async (): Promise<void> => {
  const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
  if (editor == null) throw new Error("expression editor not found");
  await userEvent.click(editor);
  await userEvent.keyboard("{End} + 1");
};

const programOf = (path: string): string => `func a() f64 {\n    return ${path}\n}`;

const textOf = async (program: arc.Arc): Promise<string> => {
  const { source } = await client.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

interface Rename {
  ch: channel.Channel;
  /** program is the program whose text names the channel. */
  program: arc.Arc;
  name: string;
  next: string;
  input: HTMLInputElement;
  /** title is the title of the dialog that plans the rename. */
  title: string;
}

/**
 * Opens the editor of a calculated channel that a program names, types a new name and
 * an edit of the expression, then presses Save, which opens the dialog of the rename.
 */
const openRename = async (expression = "return 2"): Promise<Rename> => {
  const name = uniqueName("calc");
  const ch = await client.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    expression,
  });
  const program = await client.arcs.create({
    name: uniqueName("program"),
    type: "automation",
    source: { mode: "text", text: { raw: programOf(name) } },
  });
  await openModal({ channelKey: ch.key });
  const input = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
  await waitFor(() => expect(input.value).toBe(name));
  const next = uniqueName("calc_renamed");
  fireEvent.change(input, { target: { value: next } });
  await appendToExpression();
  const title = `Rename channel ${name} to ${next}`;
  await pressSave();
  await screen.findByText(title);
  return { ch, program, name, next, input, title };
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

  describe("primary input", () => {
    const createInputs = async (): Promise<[channel.Channel, channel.Channel]> => {
      const [first, second] = await Promise.all(
        [uniqueName("first"), uniqueName("second")].map(
          async (name) =>
            await client.channels.create({
              name,
              dataType: DataType.FLOAT32,
              virtual: true,
            }),
        ),
      );
      return [first, second];
    };

    it("should show Auto for a new channel", async () => {
      await openModal();
      const trigger = await findDialogTriggerByText("Auto");
      expect(getInputItem("Primary input").contains(trigger)).toBe(true);
    });

    it("should save the primary input that the user picks", async () => {
      const [first, second] = await createInputs();
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name} + ${second.name}`,
      });
      await openModal({ channelKey: calc.output });
      fireEvent.click(await findDialogTriggerByText(first.name));
      await pickOption(second.name, "Search channels...");
      await findDialogTriggerByText(second.name);
      await pressSave();
      await waitFor(async () =>
        expect((await client.calculations.retrieve({ key: calc.key })).primary).toBe(
          second.key,
        ),
      );
    });

    it("should list only the channels that the expression reads", async () => {
      const [first, second] = await createInputs();
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name}`,
      });
      await openModal({ channelKey: calc.output });
      fireEvent.click(await findDialogTriggerByText(first.name));
      const search = await screen.findByPlaceholderText("Search channels...");
      fireEvent.change(search, { target: { value: second.name } });
      await expect
        .poll(() => screen.queryByRole("option", { name: new RegExp(second.name) }))
        .toBeNull();
      fireEvent.change(search, { target: { value: first.name } });
      await screen.findByRole("option", { name: new RegExp(first.name) });
    });

    it("should show the Core refusal of a primary input under the field on create", async () => {
      const [first, second] = await createInputs();
      const name = uniqueName("calc");
      await openModal();
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard(`return ${first.name}`);
      fireEvent.click(await findDialogTriggerByText("Auto"));
      await pickOption(second.name, "Search channels...");
      await findDialogTriggerByText(second.name);
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await within(getInputItem("Primary input")).findByText(
        /is not a channel that the expression reads/,
      );
      await expect(client.channels.retrieve(name)).rejects.toThrow();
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
        const created = await client.channels.retrieve(name);
        expect(created.expression).toBe("return 1");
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
        const created = await client.channels.retrieve(name);
        expect(created.expression).toBe("return 1");
      });
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByPlaceholderText("Channel name"),
        ),
      );
    });

    it("should not offer create more when editing a channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(ch.name),
      );
      expect(screen.queryByText("Create more")).toBeNull();
    });
  });

  describe("expression document", () => {
    it("should open the expression of an edited channel at the channel", async () => {
      const ch = await createTestCalculatedChannel(client);
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(
          new RegExp(`^arc://block/channel:${ch.key}/[^/#]+#`),
        ),
      );
    });

    it("should open the expression of a new channel at no resource", async () => {
      await openModal();
      await waitFor(() =>
        expect(getExpressionEditorURI()).toMatch(/^arc:\/\/block\/[^/#]+#/),
      );
    });
  });

  describe("edit mode", () => {
    it("should prefill the form from the existing channel and persist edits on save", async () => {
      const name = uniqueName("calc");
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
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
        expect(updated.expression).toBe("return 2");
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
    });

    it("should save over an expression that another client set during the edit", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      const key = ch.payload.calculation;
      if (key == null) throw new Error("the test user cannot retrieve the calculation");
      await openModal({ channelKey: ch.key });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      const text = () => editor.textContent.replaceAll("\u00a0", " ");
      await waitFor(() => expect(text()).toBe("return 2"));
      await userEvent.click(editor);
      await userEvent.keyboard("{End} + 1");
      await waitFor(() => expect(text()).toBe("return 2 + 1"));
      await createTestClient().calculations.setExpression(key, "return 5");
      await pressSave();
      await waitFor(async () => {
        const stored = await createTestClient().channels.retrieve(ch.key);
        expect(stored.expression).toBe("return 2 + 1");
      });
    });

    it("should keep the editor open when a save reads a channel that another client renamed during the edit", async () => {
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
      await pressSave();
      await screen.findAllByText(`undefined symbol: ${input.name}`, { exact: false });
      expect(text()).toBe(`return ${input.name} * 2 + 1`);
      const stored = await createTestClient().channels.retrieve(ch.key);
      expect(stored.expression).toBe(`return ${renamed} * 2`);
    });

    it("should show a Core change to an untouched expression in the editor", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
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

    it("should plan a rename first, and save the other edits only on Rename", async () => {
      const { ch, program, name, next, input, title } = await openRename();
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText(title)).toBeNull());
      expect(input.value).toBe(next);
      const kept = await client.channels.retrieve(ch.key);
      expect(kept.name).toBe(name);
      expect(kept.expression).toBe("return 2");
      expect(await textOf(program)).toBe(programOf(name));
      await pressSave();
      await screen.findByText(title);
      await pressRename();
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      await waitFor(async () => {
        const saved = await client.channels.retrieve(ch.key);
        expect(saved.name).toBe(next);
        expect(saved.expression).toBe("return 2 + 1");
        expect(await textOf(program)).toBe(programOf(next));
      });
    });

    it("should rename nothing and keep the editor open when the Core refuses the save on Rename", async () => {
      const source = await client.channels.create({
        name: uniqueName("calc_in"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { ch, program, name, next, input, title } = await openRename(
        `return ${source.name}`,
      );
      // The edited text names the source by its old name, so it no longer compiles.
      const renamed = uniqueName("calc_in_renamed");
      await createTestClient().channels.rename(source.key, renamed);
      await waitFor(async () => {
        const stored = await createTestClient().channels.retrieve(ch.key);
        expect(stored.expression).toBe(`return ${renamed}`);
      });
      await pressRename();
      await waitFor(() => expect(screen.queryByText(title)).toBeNull());
      await screen.findAllByText(`undefined symbol: ${source.name}`, { exact: false });
      expect(input.value).toBe(next);
      const kept = await client.channels.retrieve(ch.key);
      expect(kept.name).toBe(name);
      expect(await textOf(program)).toBe(programOf(name));
    });

    it("should keep the typed name when the rename fails after the save", async () => {
      const { ch, name, next, input, title } = await openRename();
      const apply = vi
        .spyOn(client.impact, "apply")
        .mockRejectedValueOnce(new Error("rename refused"));
      onTestFinished(() => apply.mockRestore());
      await pressRename();
      await screen.findByText("Failed to rename channel");
      // The change that the save made reaches the form before the user cancels.
      const calc = ch.payload.calculation;
      if (calc == null)
        throw new Error("the test user cannot retrieve the calculation");
      await waitFor(() => {
        const cached = client.calculations.watch({ key: calc }).getCached();
        expect(query.isLive(cached) ? cached.expression : null).toBe("return 2 + 1");
      });
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText(title)).toBeNull());
      await waitFor(() => expect(input.value).toBe(next));
      expect((await client.channels.retrieve(ch.key)).name).toBe(name);
    });

    it("should save an edit that keeps the name with no dialog", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      const input = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
      await waitFor(() => expect(input.value).toBe(ch.name));
      await appendToExpression();
      await pressSave();
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const saved = await client.channels.retrieve(ch.key);
      expect(saved.name).toBe(ch.name);
      expect(saved.expression).toBe("return 2 + 1");
    });

    it("should save the other edits with a rename that changes nothing else", async () => {
      const name = uniqueName("calc");
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      const input = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
      await waitFor(() => expect(input.value).toBe(name));
      const next = uniqueName("calc_renamed");
      fireEvent.change(input, { target: { value: next } });
      await appendToExpression();
      await pressSave();
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      const saved = await client.channels.retrieve(ch.key);
      expect(saved.name).toBe(next);
      expect(saved.expression).toBe("return 2 + 1");
    });

    it("should not report an edited channel as created", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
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
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      expect(await screen.findByDisplayValue(ch.name)).toBeTruthy();
      expect(screen.queryByText("Folder")).toBeNull();
    });
  });
});
