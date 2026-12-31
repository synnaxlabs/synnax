// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type group, project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Arc, Code } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/platform/channel";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { createActiveState } from "@/platform/project/testutil";
import {
  createConsoleWrapper,
  findDialogTriggerByText,
  getInputItem,
  MONACO_TIMEOUT,
} from "@/testutil";

const client = createTestClient();

const LANGUAGES = [Arc.LANGUAGE];

/** What the field shows with no primary input. */
const EMPTY = "Auto";

// The primary input picker lists the channels that the language server finds in the
// expression. The Console's test stack registers no language, and Monaco registers
// languages only when it first starts on a page, so this spec keeps a file of its own.
const createArcConsoleWrapper: typeof createConsoleWrapper = async (params) => {
  const { wrapper: Console, store } = await createConsoleWrapper(params);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Code.Provider languages={LANGUAGES}>{children}</Code.Provider>
    </Console>
  );
  return { wrapper: Wrapper, store };
};

const openModal = async (
  channelKey?: channel.Key,
  folder?: group.Key,
  open?: project.Project,
): Promise<void> => {
  await renderModalOpener(Channel.useCalculatedModal, [{ channelKey, group: folder }], {
    client,
    createWrapper: createArcConsoleWrapper,
    preloadedState: open == null ? undefined : { project: createActiveState(open) },
  });
};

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

const findEditor = async (): Promise<HTMLElement> =>
  await waitFor(
    () => {
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      return editor;
    },
    { timeout: MONACO_TIMEOUT },
  );

/** Replaces from the end of the expression back over from with to. */
const replaceAtEnd = async (from: string, to: string): Promise<void> => {
  await userEvent.click(await findEditor());
  await userEvent.keyboard("{End}");
  for (const _ of from) await userEvent.keyboard("{Backspace}");
  await userEvent.keyboard(to);
};

// The picker suspends while it reads a new query, so each event runs in an awaited act.
const fire = async (event: () => void): Promise<void> => {
  await act(async () => event());
};

// Opens the picker, checks that it offers shown and not hidden, and closes it.
const expectPrimaryOptions = async (
  trigger: string,
  shown: channel.Channel,
  hidden: channel.Channel,
): Promise<void> => {
  const triggerEl = await findDialogTriggerByText(trigger);
  await fire(() => fireEvent.click(triggerEl));
  const search = await screen.findByPlaceholderText("Search channels...");
  await fire(() => fireEvent.change(search, { target: { value: shown.name } }));
  await screen.findByRole(
    "option",
    { name: new RegExp(shown.name) },
    { timeout: MONACO_TIMEOUT },
  );
  await fire(() => fireEvent.change(search, { target: { value: hidden.name } }));
  await expect
    .poll(() => screen.queryByRole("option", { name: new RegExp(hidden.name) }))
    .toBeNull();
  await fire(() => fireEvent.keyDown(search, { key: "Escape" }));
  await waitFor(() =>
    expect(screen.queryByPlaceholderText("Search channels...")).toBeNull(),
  );
};

/** Picks ch in the empty field and waits until the field shows it. */
const pickPrimary = async (ch: channel.Channel): Promise<void> => {
  const trigger = await findDialogTriggerByText(EMPTY);
  await fire(() => fireEvent.click(trigger));
  const option = await screen.findByRole(
    "option",
    { name: new RegExp(ch.name) },
    { timeout: MONACO_TIMEOUT },
  );
  await fire(() => fireEvent.click(option));
  await findDialogTriggerByText(ch.name);
};

describe("useCalculatedModal", { timeout: MONACO_TIMEOUT }, () => {
  describe("primary input", () => {
    it("should list only the channels that the expression reads as the user types", async () => {
      const [first, second] = await createInputs();
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name}`,
      });
      await openModal(calc.output);
      await expectPrimaryOptions(EMPTY, first, second);
      await replaceAtEnd(first.name, second.name);
      await expectPrimaryOptions(EMPTY, second, first);
    });

    it("should say that a new expression reads no channels", async () => {
      await openModal();
      const auto = await findDialogTriggerByText(EMPTY);
      await fire(() => fireEvent.click(auto));
      await screen.findByText("The expression reads no channels");
      expect(screen.queryByText("Did not retrieve channels")).toBeNull();
    });

    it("should empty the field while the expression does not read the primary input", async () => {
      const [first, second] = await createInputs();
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name}`,
        primary: first.key,
      });
      await openModal(calc.output);
      await findDialogTriggerByText(first.name);
      await replaceAtEnd(first.name, second.name);
      await findDialogTriggerByText(EMPTY);
      await replaceAtEnd(second.name, first.name);
      await findDialogTriggerByText(first.name);
    });

    it("should save a new channel with no primary input after the expression stops reading the choice", async () => {
      const [first, second] = await createInputs();
      const name = uniqueName("calc");
      await openModal();
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      await userEvent.click(await findEditor());
      await userEvent.keyboard(`return ${second.name}`);
      await pickPrimary(second);
      await replaceAtEnd(second.name, first.name);
      await findDialogTriggerByText(EMPTY);
      await fire(() => fireEvent.click(findButton("Create")));
      await waitFor(async () => {
        const { calculation } = (await client.channels.retrieve(name)).payload;
        if (calculation == null) throw new Error("the channel has no calculation");
        const { primary, reads } = await client.calculations.retrieve({
          key: calculation,
        });
        expect(reads).toEqual([first.key]);
        expect(primary).toBeUndefined();
      });
    });

    it("should list only the channel at a path that the expression reads", async () => {
      const leaf = uniqueName("pt");
      // Two channels share the name, and only one is in the folder.
      const create = async () =>
        await client.channels.create({
          name: leaf,
          dataType: DataType.FLOAT32,
          virtual: true,
        });
      const folder = await client.groups.create({
        name: uniqueName("stand"),
        scope: "channel",
      });
      const inFolder = await create();
      await client.batch.send(
        client.channels.setGroupRequest(inFolder.key, folder.key),
      );
      await create();
      await openModal();
      await userEvent.click(await findEditor());
      await userEvent.keyboard(`return ${folder.name}.${leaf}`);
      const auto = await findDialogTriggerByText(EMPTY);
      await fire(() => fireEvent.click(auto));
      await screen.findByPlaceholderText("Search channels...");
      // Each option carries the key of its channel as its id, and the query of the
      // picker answers in one read.
      const options = await screen.findAllByRole(
        "option",
        { name: new RegExp(leaf) },
        { timeout: MONACO_TIMEOUT },
      );
      expect(options.map(({ id }) => id)).toEqual([String(inFolder.key)]);
    });

    it("should list only the top-level channel for a bare name that the expression reads", async () => {
      const leaf = uniqueName("pt");
      // Two channels share the name, and only one is at the top level.
      const create = async () =>
        await client.channels.create({
          name: leaf,
          dataType: DataType.FLOAT32,
          virtual: true,
        });
      const folder = await client.groups.create({
        name: uniqueName("stand"),
        scope: "channel",
      });
      const inFolder = await create();
      await client.batch.send(
        client.channels.setGroupRequest(inFolder.key, folder.key),
      );
      const top = await create();
      await openModal();
      await userEvent.click(await findEditor());
      await userEvent.keyboard(`return ${leaf}`);
      const auto = await findDialogTriggerByText(EMPTY);
      await fire(() => fireEvent.click(auto));
      await screen.findByPlaceholderText("Search channels...");
      const options = await screen.findAllByRole(
        "option",
        { name: new RegExp(leaf) },
        { timeout: MONACO_TIMEOUT },
      );
      expect(options.map(({ id }) => id)).toEqual([String(top.key)]);
    });

    describe("two projects with a channel at one path", () => {
      /** Creates a project with a channel folder that holds a channel called leaf. */
      const createStand = async (folderName: string, leaf: string) => {
        const stand = await client.projects.create({ name: uniqueName("project") });
        const folder = await client.groups.create({
          name: folderName,
          scope: "channel",
          parent: project.resourceID(stand.key),
        });
        const input = await client.channels.create({
          name: leaf,
          dataType: DataType.FLOAT32,
          virtual: true,
          group: folder.key,
        });
        return { folder, input, stand };
      };

      const expectOnlyOption = async (
        leaf: string,
        { key }: channel.Channel,
      ): Promise<void> => {
        const auto = await findDialogTriggerByText(EMPTY);
        await fire(() => fireEvent.click(auto));
        await screen.findByPlaceholderText("Search channels...");
        const options = await screen.findAllByRole(
          "option",
          { name: new RegExp(leaf) },
          { timeout: MONACO_TIMEOUT },
        );
        expect(options.map(({ id }) => id)).toEqual([String(key)]);
      };

      it("should list only the channel in the project of a new channel's folder", async () => {
        const [folderName, leaf] = [uniqueName("stand"), uniqueName("pt")];
        const { folder, input } = await createStand(folderName, leaf);
        await createStand(folderName, leaf);
        await openModal(undefined, folder.key);
        await userEvent.click(await findEditor());
        await userEvent.keyboard(`return ${folderName}.${leaf}`);
        await expectOnlyOption(leaf, input);
      });

      it("should list only the channel in the open project for a new channel with no folder", async () => {
        const [folderName, leaf] = [uniqueName("stand"), uniqueName("pt")];
        const { input, stand } = await createStand(folderName, leaf);
        await createStand(folderName, leaf);
        await openModal(undefined, undefined, stand);
        await userEvent.click(await findEditor());
        await userEvent.keyboard(`return ${folderName}.${leaf}`);
        await expectOnlyOption(leaf, input);
      });

      it("should list only the channel in the project of a stored calculation", async () => {
        const [folderName, leaf] = [uniqueName("stand"), uniqueName("pt")];
        const { folder, input } = await createStand(folderName, leaf);
        await createStand(folderName, leaf);
        const calc = await client.calculations.create({
          name: uniqueName("calc"),
          group: folder.key,
          expression: `return ${folderName}.${leaf}`,
        });
        await openModal(calc.output);
        await userEvent.click(await findEditor());
        await userEvent.keyboard("{End} + 1");
        await expectOnlyOption(leaf, input);
      });
    });

    it("should keep the choice through a refused save and store it once the expression reads it again", async () => {
      const [first, second] = await createInputs();
      const calc = await client.calculations.create({
        name: uniqueName("calc"),
        expression: `return ${first.name} + ${second.name}`,
      });
      await openModal(calc.output);
      await pickPrimary(second);
      const unknown = uniqueName("unknown");
      await replaceAtEnd(second.name, unknown);
      await findDialogTriggerByText(EMPTY);
      await fire(() => fireEvent.click(findButton("Save")));
      await screen.findAllByText(`undefined symbol: ${unknown}`, { exact: false });
      await replaceAtEnd(unknown, second.name);
      await findDialogTriggerByText(second.name);
      await fire(() => fireEvent.click(findButton("Save")));
      await waitFor(async () =>
        expect((await client.calculations.retrieve({ key: calc.key })).primary).toBe(
          second.key,
        ),
      );
    });

    it("should show the Core refusal of a primary input under the field on create", async () => {
      const [untimed] = await createInputs();
      const timed = await client.channels.create({
        name: uniqueName("timed"),
        dataType: DataType.FLOAT32,
      });
      const name = uniqueName("calc");
      await openModal();
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      await userEvent.click(await findEditor());
      await userEvent.keyboard(`return ${untimed.name} + ${timed.name}`);
      await pickPrimary(untimed);
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await within(getInputItem("Primary input")).findByText(
        /has no stored timestamps/,
        undefined,
        { timeout: MONACO_TIMEOUT },
      );
      await expect(client.channels.retrieve(name)).rejects.toThrow();
    });
  });
});
