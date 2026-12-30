// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label } from "@synnaxlabs/client";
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
import { afterEach, assert, describe, expect, it, vi } from "vitest";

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
  const stored = async () => (await client.labels.retrieve(key)).name;
  return { client, key, input, send, stored };
};

const type = (input: HTMLInputElement, value: string) =>
  fireEvent.change(input, { target: { value } });

describe("the name field of a label", () => {
  afterEach(() => vi.restoreAllMocks());

  it("should keep the space of a name that the user types slowly", async () => {
    const { input, stored, send, key } = await setup();
    type(input, "");
    for (const letter of "Hot fire") {
      type(input, input.value + letter);
      // Longer than the pause after which the form sends an edit.
      await act(async () => await new Promise((r) => setTimeout(r, KEY_GAP)));
    }
    expect(input.value).toBe("Hot fire");
    await waitFor(async () => expect(await stored()).toBe("Hot fire"));
    expect(JSON.stringify(dispatchesTo(send, "/label/dispatch", key))).not.toContain(
      '"Hot "',
    );
  });

  it.each(["  Hot fire ", "\tHot fire\u00A0"])(
    "should save a paste of %j without the spaces at its ends",
    async (pasted) => {
      const { input, stored } = await setup();
      type(input, pasted);
      expect(input.value).toBe(pasted);
      await waitFor(async () => expect(await stored()).toBe("Hot fire"));
      expect(input.value).toBe(pasted);
      act(() => input.blur());
      expect(input.value).toBe("Hot fire");
    },
  );
});
