// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { label } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { id } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, Suspense } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Label } from "@/label";
import { createAsyncSynnaxWrapper } from "@/testutil";

const KEY_GAP = 300;

const Editor = ({ itemKey }: { itemKey: label.Key }): ReactElement => {
  const { form } = Label.useForm({ query: { key: itemKey } });
  return (
    <Form.Form<typeof Label.formSchema> {...form}>
      <Label.Fields />
    </Form.Form>
  );
};

const setup = async () => {
  const client = createTestClient();
  const wrapper = await createAsyncSynnaxWrapper({ client });
  await waitForStreamLive(client.connection);
  const { key } = await client.labels.create({
    name: `Tank ${id.create()}`,
    color: { type: "fixed", value: "#00FF00" },
  });
  const send = spyOnSend(client);
  render(
    <Suspense fallback={null}>
      <Editor itemKey={key} />
    </Suspense>,
    { wrapper },
  );
  const input = await screen.findByLabelText<HTMLInputElement>("Label name");
  act(() => input.focus());
  // The client that types holds unsaved edits in its cache, so a new one reads.
  const stored = async () => (await createTestClient().labels.retrieve(key)).name;
  return { key, input, send, stored };
};

const type = (input: HTMLInputElement, value: string) =>
  fireEvent.change(input, { target: { value } });

describe("the name field of a label", () => {
  afterEach(() => vi.restoreAllMocks());

  it("should keep the space of a name that the user types slowly", async () => {
    const { input, stored, send, key } = await setup();
    // The Core keeps label names unique, so each name on the way needs the key.
    const start = `Hot${id.create()}`;
    type(input, start);
    for (const letter of " fire") {
      type(input, input.value + letter);
      // Longer than the pause after which the form sends an edit.
      await act(async () => await new Promise((r) => setTimeout(r, KEY_GAP)));
    }
    expect(input.value).toBe(`${start} fire`);
    await waitFor(async () => expect(await stored()).toBe(`${start} fire`));
    const sent = JSON.stringify(dispatchesTo(send, "/label/dispatch", key));
    expect(sent).toContain(`"${start} f"`);
    expect(sent).not.toContain(`"${start} "`);
  });

  it.each([
    ["spaces", "  ", " "],
    ["a tab and a no-break space", "\t", "\u00A0"],
  ])("should save a paste without %s at its ends", async (_, before, after) => {
    const { input, stored } = await setup();
    const saved = `Hot fire ${id.create()}`;
    const pasted = `${before}${saved}${after}`;
    type(input, pasted);
    expect(input.value).toBe(pasted);
    await waitFor(async () => expect(await stored()).toBe(saved));
    expect(input.value).toBe(pasted);
    act(() => input.blur());
    expect(input.value).toBe(saved);
  });

  it("should not send a name of only spaces", async () => {
    const { input, stored } = await setup();
    const name = await stored();
    type(input, " \t\u00A0");
    await act(async () => await new Promise((r) => setTimeout(r, KEY_GAP)));
    expect(screen.getAllByText("Name is required")).toHaveLength(1);
    expect(await stored()).toBe(name);
  });
});
