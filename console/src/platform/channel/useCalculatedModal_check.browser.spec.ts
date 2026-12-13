// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc, channel, Synnax } from "@synnaxlabs/client";
import { createTestClient, newCalculatedChannel } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/platform/channel";
import { findButton, pressEscape, renderModalOpener } from "@/platform/modals/testutil";
import { MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

const programOf = (path: string): string => `func a() f64 {\n    return ${path}\n}`;

const textOf = async (program: arc.Arc): Promise<string> => {
  const { source } = await client.arcs.retrieve(program.key);
  if (source.mode !== "text") throw new Error("expected a program written as text");
  return source.text.raw;
};

/** @returns the expression of the calculation that writes the channel. */
const expressionOf = async (from: Synnax, ch: channel.Key): Promise<string> => {
  const { payload } = await from.channels.retrieve(ch);
  if (payload.calculation == null) throw new Error("the channel has no calculation");
  return (await from.calculations.retrieve({ key: payload.calculation })).expression;
};

describe("calculated channel editor rename checks", { timeout: MONACO_TIMEOUT }, () => {
  it("should close only the change dialog on Escape and keep the editor and its edits", async () => {
    const name = uniqueName("calc");
    const ch = await newCalculatedChannel(client, "return 2", name);
    const program = await client.arcs.create({
      name: uniqueName("program"),
      type: "automation",
      source: { mode: "text", text: { raw: programOf(name) } },
    });
    await renderModalOpener(Channel.useCalculatedModal, [{ channelKey: ch.key }], {
      client,
    });
    const input = await screen.findByPlaceholderText<HTMLInputElement>("Channel name");
    await waitFor(
      () => expect(document.querySelector(".pluto-editor")).not.toBeNull(),
      {
        timeout: MONACO_TIMEOUT,
      },
    );
    await waitFor(() => expect(input.value).toBe(name));
    const next = uniqueName("calc_renamed");
    fireEvent.change(input, { target: { value: next } });
    const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
    if (editor == null) throw new Error("expression editor not found");
    await userEvent.click(editor);
    await userEvent.keyboard("{End} + 1");
    await act(async () => {
      fireEvent.click(findButton("Save"));
    });
    const title = `Rename channel ${name} to ${next}`;
    await screen.findByText(title);
    await pressEscape();
    await waitFor(() => expect(screen.queryByText(title)).toBeNull());
    const kept = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
    expect(kept.value).toBe(next);
    // Monaco shows each space as a no-break space.
    const shown = document.querySelector(".pluto-editor .view-lines")?.textContent;
    expect(shown?.replace(/\u00a0/g, " ")).toBe("return 2 + 1");
    const stored = await client.channels.retrieve(ch.key);
    expect(stored.name).toBe(name);
    expect(await expressionOf(client, ch.key)).toBe("return 2");
    expect(await textOf(program)).toBe(programOf(name));
  });
});
