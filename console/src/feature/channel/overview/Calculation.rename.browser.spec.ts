// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient, newCalculatedChannel } from "@synnaxlabs/client/testutil";
import { Arc } from "@synnaxlabs/pluto";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import {
  preloadOverview,
  renderOverview,
  startCalculationEdit,
} from "@/feature/channel/overview/testutil";
import { findExpressionEditor } from "@/platform/channel/testutil";
import { MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

await preloadOverview();

// The Console's test stack registers no language, so no language server offers a
// rename. Monaco registers languages only when it first starts on a page, so this spec
// keeps a file of its own.
const LANGUAGES = [Arc.LANGUAGE];

/** @returns the middle of match in element, from the top left corner of element. */
const pointAt = (element: HTMLElement, match: string): { x: number; y: number } => {
  const start = element.textContent.indexOf(match);
  if (start < 0) throw new Error(`${match} not found`);
  let offset = start + Math.floor(match.length / 2);
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node != null; node = walker.nextNode()) {
    const length = node.textContent?.length ?? 0;
    if (offset >= length) {
      offset -= length;
      continue;
    }
    const range = document.createRange();
    range.setStart(node, offset);
    range.setEnd(node, offset + 1);
    const char = range.getBoundingClientRect();
    const box = element.getBoundingClientRect();
    return {
      x: char.left + char.width / 2 - box.left,
      y: char.top + char.height / 2 - box.top,
    };
  }
  throw new Error(`${match} not found`);
};

const press = async (name: string): Promise<void> => {
  const button = await screen.findByRole("button", { name });
  await act(async () => fireEvent.click(button));
};

describe("Channel.Overview calculation", { timeout: MONACO_TIMEOUT }, () => {
  it("should keep a rename from its own editor and a later edit on Save", async () => {
    const input = await client.channels.create({
      name: uniqueName("calc_in").toLowerCase(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const ch = await newCalculatedChannel(
      client,
      `return ${input.name} * 2`,
      uniqueName("calc"),
    );
    const key = ch.payload.calculation;
    assertDefined(key, "the test user cannot retrieve the calculation");
    await renderOverview(ch.key, { languages: LANGUAGES });
    await startCalculationEdit();
    const editor = await findExpressionEditor();
    const text = () => editor.textContent.replaceAll("\u00a0", " ");
    await waitFor(() => expect(text()).toBe(`return ${input.name} * 2`));
    const position = pointAt(editor, input.name);
    await userEvent.click(editor, { position });
    // The menu shows rename once the language server confirms it at the cursor.
    await waitFor(
      async () => {
        await userEvent.click(editor, { position, button: "right" });
        expect(screen.getByRole("menuitem", { name: "Rename" })).toBeTruthy();
      },
      { timeout: MONACO_TIMEOUT },
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Rename" }));
    const box = await waitFor(() => {
      const found = document.querySelector<HTMLInputElement>(".rename-box input");
      assertDefined(found, "rename input not found");
      return found;
    });
    const renamed = uniqueName("calc_in_renamed");
    await userEvent.fill(box, renamed);
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(text()).toBe(`return ${renamed} * 2`));
    await waitFor(async () =>
      expect((await client.channels.retrieve(input.key)).handle).toBe(renamed),
    );
    await userEvent.click(editor);
    await userEvent.keyboard("{End} + 1");
    await waitFor(() => expect(text()).toBe(`return ${renamed} * 2 + 1`));
    await press("Save");
    await waitFor(async () => {
      const stored = await createTestClient().calculations.retrieve({ key });
      expect(stored.expression).toBe(`return ${renamed} * 2 + 1`);
    });
  });
});
