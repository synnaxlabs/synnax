// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task, TimeRange, TimeStamp } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, Suspense } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Color } from "@/color";
import { Enumeration } from "@/enumeration";
import { ICD } from "@/icd";
import { Item } from "@/item";
import { Label } from "@/label";
import { Ranger } from "@/ranger";
import { Scale } from "@/scale";
import { Task } from "@/task";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Text } from "@/text";

type Client = ReturnType<typeof createTestClient>;

/** A type of record whose form saves while the user types. */
interface Case {
  /** Where the client sends the edits of the record. */
  target: string;
  create: (client: Client, name: string) => Promise<{ key: string }>;
  retrieve: (client: Client, key: string) => Promise<{ name: string }>;
  useForm: (params: { query: { key: string } }) => { form: unknown };
}

const FIXED = { type: "fixed", value: "#00FF00" } as const;

const useTaskForm = Task.createForm({
  schemas: {
    type: z.literal("pagerduty_alert"),
    config: z.object({}).loose(),
    statusData: z.unknown(),
  } as unknown as task.Schemas,
});

const CASES: Record<string, Case> = {
  "text style": {
    target: "/text/style/dispatch",
    create: async (c, name) =>
      await c.textStyles.create({ name, size: 20, weight: 600 }),
    retrieve: async (c, key) => await c.textStyles.retrieve(key),
    useForm: Text.useForm,
  },
  color: {
    target: "/color/dispatch",
    create: async (c, name) => await c.colors.create({ name, light: "#00FF00" }),
    retrieve: async (c, key) => await c.colors.retrieve(key),
    useForm: Color.useForm,
  },
  label: {
    target: "/label/dispatch",
    create: async (c, name) => await c.labels.create({ name, color: FIXED }),
    retrieve: async (c, key) => await c.labels.retrieve(key),
    useForm: Label.useForm,
  },
  enumeration: {
    target: "/enumeration/dispatch",
    create: async (c, name) => await c.enumerations.create({ name, entries: [] }),
    retrieve: async (c, key) => await c.enumerations.retrieve(key),
    useForm: Enumeration.useForm,
  },
  ICD: {
    target: "/icd/dispatch",
    create: async (c, name) => await c.icds.create({ name, messages: [] }),
    retrieve: async (c, key) => await c.icds.retrieve(key),
    useForm: ICD.useForm,
  },
  range: {
    target: "/range/dispatch",
    create: async (c, name) =>
      await c.ranges.create({
        name,
        timeRange: new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2)),
      }),
    retrieve: async (c, key) => await c.ranges.retrieve(key),
    useForm: Ranger.useForm,
  },
  scale: {
    target: "/scale/dispatch",
    create: async (c, name) =>
      await c.scales.create(Scale.createDraft(name, "V", { lower: 0, upper: 10 })),
    retrieve: async (c, key) => await c.scales.retrieve(key),
    useForm: Scale.useForm,
  },
  task: {
    target: "/task/dispatch",
    create: async (c, name) => {
      const rack = await c.racks.create({ name: uniqueName("rack") });
      return await rack.createTask({ name, type: "pagerduty_alert", config: {} });
    },
    retrieve: async (c, key) => await c.tasks.retrieve({ key }),
    useForm: useTaskForm as unknown as Case["useForm"],
  },
};

const path = deep.path<{ name: string }>();

/** Longer than the pause after which a form sends an edit. */
const PAUSE = 300;

const pause = async () =>
  await act(async () => await new Promise((resolve) => setTimeout(resolve, PAUSE)));

const type = (input: HTMLInputElement, text: string) =>
  fireEvent.change(input, { target: { value: input.value + text } });

const setup = async ({ create, retrieve, useForm }: Case) => {
  const client = createTestClient();
  const wrapper = await createAsyncSynnaxWrapper({ client });
  await waitForStreamLive(client.connection);
  const name = uniqueName("Tank");
  const { key } = await create(client, name);
  const Editor = (): ReactElement => {
    const { form } = useForm({ query: { key } });
    return (
      <Form.Form {...(form as Form.UseReturn<z.ZodType>)}>
        <Item.NameField path={path.name} />
      </Form.Form>
    );
  };
  const send = spyOnSend(client);
  render(
    <Suspense fallback={null}>
      <Editor />
    </Suspense>,
    { wrapper },
  );
  const input = await screen.findByLabelText<HTMLInputElement>(/^Name/);
  act(() => input.focus());
  // The client that types holds unsaved edits in its cache, so a new one reads.
  const stored = async () => (await retrieve(createTestClient(), key)).name;
  return { name, input, send, stored, recordKey: key };
};

describe("Item.NameField", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each(Object.keys(CASES))(
    "should keep a space at the end of the name of a %s while the user pauses",
    async (key) => {
      const { target } = CASES[key];
      const { name, input, send, stored, recordKey } = await setup(CASES[key]);
      type(input, "1 ");
      await pause();
      expect(input.value).toBe(`${name}1 `);
      expect(await stored()).toBe(`${name}1`);
      type(input, "hall");
      expect(input.value).toBe(`${name}1 hall`);
      await waitFor(async () => expect(await stored()).toBe(`${name}1 hall`));
      const sent = JSON.stringify(dispatchesTo(send, target, recordKey));
      expect(sent).toContain(`"${name}1"`);
      expect(sent).not.toContain(`"${name}1 "`);
      expect(screen.queryByText(/whitespace|required/i)).toBeNull();
    },
  );

  it.each(Object.keys(CASES))(
    "should show the saved name of a %s after the user leaves the field",
    async (key) => {
      const { name, input, stored } = await setup(CASES[key]);
      type(input, " hall ");
      act(() => input.blur());
      expect(input.value).toBe(`${name} hall`);
      await waitFor(async () => expect(await stored()).toBe(`${name} hall`));
    },
  );
});
