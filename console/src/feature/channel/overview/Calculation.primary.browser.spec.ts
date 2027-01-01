// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type calculation, channel, type project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Arc } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  preloadOverview,
  renderOverview,
  startCalculationEdit,
} from "@/feature/channel/overview/testutil";
import {
  createInputs,
  createStand,
  findPrimaryOptions,
  openPrimary,
  pickPrimary,
  replaceAtEnd,
} from "@/platform/channel/testutil";
import { findDialogTriggerByText, MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

await preloadOverview();

// The line lists the channels that the language server finds in the expression. The
// Console's test stack registers no language, and Monaco registers languages only when
// it first starts on a page, so this spec keeps a file of its own.
const LANGUAGES = [Arc.LANGUAGE];

/** What the line shows with no primary input. */
const EMPTY = "Auto";

const press = async (name: string): Promise<void> => {
  const button = await screen.findByRole("button", { name });
  await act(async () => fireEvent.click(button));
};

/** Opens the page of the output of a calculation, in the edit mode. */
const openEdit = async (
  { output }: calculation.Calculation,
  project?: project.Key,
): Promise<void> => {
  await renderOverview(output, { languages: LANGUAGES, project });
  await startCalculationEdit();
};

const create = async (
  expression: string,
  primary?: channel.Channel,
): Promise<calculation.Calculation> =>
  await client.calculations.create({
    name: uniqueName("calc"),
    expression,
    primary: primary?.key,
  });

/** Saves, and resolves with the stored calculation once the edit mode ends. */
const save = async ({
  key,
}: calculation.Calculation): Promise<calculation.Calculation> => {
  await press("Save");
  await screen.findByRole("button", { name: "Edit calculation" });
  return await createTestClient().calculations.retrieve({ key });
};

// Opens the picker, checks that it offers shown and not hidden, and closes it.
const expectOptions = async (
  shown: channel.Channel,
  hidden: channel.Channel,
): Promise<void> => {
  const search = await openPrimary(EMPTY);
  const find = async (value: string): Promise<void> => {
    await act(async () => fireEvent.change(search, { target: { value } }));
  };
  await find(shown.name);
  await findPrimaryOptions(shown.name);
  await find(hidden.name);
  await expect
    .poll(() => screen.queryByRole("option", { name: new RegExp(hidden.name) }))
    .toBeNull();
  await act(async () => fireEvent.keyDown(search, { key: "Escape" }));
  await waitFor(() =>
    expect(screen.queryByPlaceholderText("Search channels...")).toBeNull(),
  );
};

describe("Channel.Overview calculation", { timeout: MONACO_TIMEOUT }, () => {
  describe("primary input", () => {
    it("should list only the channels that the expression reads as the user types", async () => {
      const [first, second] = await createInputs(client);
      await openEdit(await create(`return ${first.name}`));
      await expectOptions(first, second);
      await replaceAtEnd(first.name, second.name);
      await expectOptions(second, first);
    });

    it("should list only the channel in the project of the calculation", async () => {
      const [folderName, name] = [uniqueName("stand"), uniqueName("pt")];
      const { project, folder, input } = await createStand(client, folderName, name);
      await createStand(client, folderName, name);
      await openEdit(
        await client.calculations.create({
          name: uniqueName("calc"),
          group: folder.key,
          expression: "return 1",
        }),
        project.key,
      );
      await replaceAtEnd("1", `${folderName}.${name}`);
      await openPrimary(EMPTY);
      const options = await findPrimaryOptions(name);
      expect(options.map(({ id }) => id)).toEqual([String(input.key)]);
    });

    it("should show Auto while the expression does not read the primary input", async () => {
      const [first, second] = await createInputs(client);
      await openEdit(await create(`return ${first.name}`, first));
      await findDialogTriggerByText(first.name);
      await replaceAtEnd(first.name, second.name);
      await findDialogTriggerByText(EMPTY);
      await replaceAtEnd(second.name, first.name);
      await findDialogTriggerByText(first.name);
    });

    it("should keep the primary input when only the expression changes", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name} + ${second.name}`, first);
      await openEdit(calc);
      await replaceAtEnd(second.name, "1");
      // The picker lists only the first input once the server answers for the new text.
      await openPrimary(first.name);
      await findPrimaryOptions(first.name);
      await expect
        .poll(() => screen.queryByRole("option", { name: new RegExp(second.name) }), {
          timeout: MONACO_TIMEOUT,
        })
        .toBeNull();
      await act(async () =>
        fireEvent.keyDown(screen.getByPlaceholderText("Search channels..."), {
          key: "Escape",
        }),
      );
      expect(await save(calc)).toMatchObject({
        expression: `return ${first.name} + 1`,
        primary: first.key,
      });
    });

    it("should keep the primary input when Save comes right after the last key", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name} + ${second.name}`, first);
      await openEdit(calc);
      // The language server finds no channels in an expression that ends in an operator.
      await replaceAtEnd(second.name, " ");
      await findDialogTriggerByText(EMPTY);
      await replaceAtEnd(" ", "1");
      expect(await save(calc)).toMatchObject({
        expression: `return ${first.name} + 1`,
        primary: first.key,
      });
    });

    it("should clear the primary input on Save when the expression stops reading it", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name}`, first);
      await openEdit(calc);
      await replaceAtEnd(first.name, second.name);
      await findDialogTriggerByText(EMPTY);
      const saved = await save(calc);
      expect(saved.reads).toEqual([second.key]);
      expect(saved.primary).toBeUndefined();
      expect(screen.queryByText("Primary input")).toBeNull();
    });

    it("should save none for a new choice that the expression stops reading", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name} + ${second.name}`, first);
      await openEdit(calc);
      await pickPrimary(first.name, second.name);
      await replaceAtEnd(second.name, "1");
      await findDialogTriggerByText(EMPTY);
      expect((await save(calc)).primary).toBeUndefined();
    });

    it("should save none for that choice after another change resets the form", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name} + ${second.name}`, first);
      await openEdit(calc);
      await pickPrimary(first.name, second.name);
      await replaceAtEnd(second.name, "1");
      await findDialogTriggerByText(EMPTY);
      // The form takes the changed record, and keeps only what the user edited.
      const description = uniqueName("description");
      await createTestClient().channels.dispatch(calc.output, [
        channel.set({ path: ["description"], value: description }),
      ]);
      await screen.findByDisplayValue(description);
      await findDialogTriggerByText(EMPTY);
      expect((await save(calc)).primary).toBeUndefined();
    });

    it("should keep the choice through a refused save and store it once the expression reads it again", async () => {
      const [first, second] = await createInputs(client);
      const calc = await create(`return ${first.name} + ${second.name}`);
      await openEdit(calc);
      await pickPrimary(EMPTY, second.name);
      const unknown = uniqueName("unknown");
      await replaceAtEnd(second.name, unknown);
      await findDialogTriggerByText(EMPTY);
      await press("Save");
      await screen.findAllByText(`undefined symbol: ${unknown}`, { exact: false });
      await replaceAtEnd(unknown, second.name);
      await findDialogTriggerByText(second.name);
      expect((await save(calc)).primary).toBe(second.key);
    });
  });
});
