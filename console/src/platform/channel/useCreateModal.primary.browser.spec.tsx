// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type group, type project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Arc, Code } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/platform/channel";
import {
  createInputs,
  createStand,
  findExpressionEditor,
  findPrimaryOptions,
  openPrimary,
  pickPrimary,
  replaceAtEnd,
} from "@/platform/channel/testutil";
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
// Each spec here must wait for an answer of the server: a modal that closes while the
// server starts logs errors, which fail the next spec.
const createArcConsoleWrapper: typeof createConsoleWrapper = async (params) => {
  const { wrapper: Console, store } = await createConsoleWrapper(params);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Code.Provider languages={LANGUAGES}>{children}</Code.Provider>
    </Console>
  );
  return { wrapper: Wrapper, store };
};

const openModal = async (folder?: group.Key, open?: project.Project): Promise<void> => {
  await renderModalOpener(
    Channel.useCreateModal,
    [{ group: folder, kind: "calculated" }],
    {
      client,
      createWrapper: createArcConsoleWrapper,
      preloadedState: open == null ? undefined : { project: createActiveState(open) },
    },
  );
};

/** Opens the empty picker and checks that it offers only the channel under its name. */
const expectOnlyOption = async (
  name: string,
  { key }: channel.Channel,
): Promise<void> => {
  await openPrimary(EMPTY);
  // Each option carries the key of its channel as its id, and the query of the picker
  // answers in one read.
  const options = await findPrimaryOptions(name);
  expect(options.map(({ id }) => id)).toEqual([String(key)]);
};

describe("useCreateModal primary input", { timeout: MONACO_TIMEOUT }, () => {
  describe("primary input", () => {
    it("should save a new channel with no primary input after the expression stops reading the choice", async () => {
      const [first, second] = await createInputs(client);
      const name = uniqueName("calc");
      await openModal();
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      await userEvent.click(await findExpressionEditor());
      await userEvent.keyboard(`return ${second.name}`);
      await pickPrimary(EMPTY, second.name);
      await replaceAtEnd(second.name, first.name);
      await findDialogTriggerByText(EMPTY);
      await act(async () => fireEvent.click(findButton("Create")));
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
      await userEvent.click(await findExpressionEditor());
      await userEvent.keyboard(`return ${folder.name}.${leaf}`);
      await expectOnlyOption(leaf, inFolder);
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
      await userEvent.click(await findExpressionEditor());
      await userEvent.keyboard(`return ${leaf}`);
      await expectOnlyOption(leaf, top);
    });

    describe("two projects with a channel at one path", () => {
      it("should list only the channel in the project of a new channel's folder", async () => {
        const [folderName, leaf] = [uniqueName("stand"), uniqueName("pt")];
        const { folder, input } = await createStand(client, folderName, leaf);
        await createStand(client, folderName, leaf);
        await openModal(folder.key);
        await userEvent.click(await findExpressionEditor());
        await userEvent.keyboard(`return ${folderName}.${leaf}`);
        await expectOnlyOption(leaf, input);
      });

      it("should list only the channel in the open project for a new channel with no folder", async () => {
        const [folderName, leaf] = [uniqueName("stand"), uniqueName("pt")];
        const { input, project: stand } = await createStand(client, folderName, leaf);
        await createStand(client, folderName, leaf);
        await openModal(undefined, stand);
        await userEvent.click(await findExpressionEditor());
        await userEvent.keyboard(`return ${folderName}.${leaf}`);
        await expectOnlyOption(leaf, input);
      });
    });

    it("should show the Core refusal of a primary input under the field on create", async () => {
      const [untimed] = await createInputs(client);
      const timed = await client.channels.create({
        name: uniqueName("timed"),
        dataType: DataType.FLOAT32,
      });
      const name = uniqueName("calc");
      await openModal();
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      await userEvent.click(await findExpressionEditor());
      await userEvent.keyboard(`return ${untimed.name} + ${timed.name}`);
      await pickPrimary(EMPTY, untimed.name);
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
