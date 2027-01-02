// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  opcua,
  scale,
  type Synnax,
  task,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { createTestClient, failRequests, spyOnSend } from "@synnaxlabs/client/testutil";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Telem } from "@synnaxlabs/lyra/telem";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Scale } from "@/platform/scale";
import {
  awaitScaleOf,
  clickNewScale,
  createScale,
  openScalePicker,
  pickNoScale,
  pickScale,
} from "@/platform/scale/testutil";
import { Task } from "@/platform/task";
import {
  awaitEditableForm,
  clickDeploy,
  commitFieldInput,
  createTaskReadOnlyClient,
  planChannelNames,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { Session } from "@/session";

const schemas = {
  type: z.literal("opc_read"),
  config: opcua.readConfigZ,
  statusData: z.object({ running: z.boolean() }).nullish(),
};

const { channels } = deep.path<Task.Values<typeof schemas>>().config;

const client = createTestClient();

type OnConfigure = Task.OnConfigure<(typeof schemas)["config"]>;

interface RenderOptions extends Partial<
  Pick<Scale.SectionProps, "unit" | "range" | "rawPath">
> {
  as?: Synnax;
  onConfigure?: OnConfigure;
}

/** Renders the scaling of the first input of a task, in a real task form. */
const renderSection = async (
  tsk: task.Task,
  {
    as = client,
    onConfigure = async (_, config) => [config, 0],
    ...props
  }: RenderOptions = {},
) => {
  const Form: FC = () => {
    const inputs = PForm.useFieldValue(channels);
    const [input] = inputs;
    return (
      <>
        <Scale.Section
          path={channels[input.key].scale}
          channelPath={channels[input.key].channel}
          scales={Scale.keysOf(inputs)}
          {...props}
        />
        <output aria-label="Library item">
          {Session.Nav.useSelectItem("library")}
        </output>
      </>
    );
  };
  const Renderer = Task.wrapForm<typeof schemas>({
    Form,
    schemas,
    deployConfigZ: schemas.config,
    type: "opc_read",
    onConfigure,
  });
  return await renderTaskFormTab(Renderer, {
    client,
    as,
    taskKey: tsk.key,
  });
};

type Input = Partial<opcua.ReadChannel>;

/** Creates a task whose inputs hold the given fields. */
const createTask = async (...inputs: Input[]): Promise<task.Task> =>
  await client.tasks.create({
    name: uniqueName("task"),
    type: "opc_read",
    config: opcua.readConfigZ.parse({
      channels: inputs.map((input, i) => ({
        key: `input${i}`,
        nodeName: `Node ${i}`,
        nodeId: `NS=2;I=${i}`,
        ...input,
      })),
    }),
  });

const exists = async (key: scale.Key): Promise<boolean> => {
  const where = { key: { in: [key] } };
  return (await createTestClient().scales.retrieve({ where })).length === 1;
};

const commit = (label: string, value: string): void =>
  commitFieldInput(screen.getByLabelText<HTMLInputElement>(label), value);

describe("Scale.Section", () => {
  it("should save the picked scale, and drop it for No scale", async () => {
    const s = await createScale(client);
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await pickScale(s.name);
    expect((await awaitScaleOf(client, tsk.key)).key).toBe(s.key);
    await pickNoScale();
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({ key: tsk.key });
      expect(opcua.readConfigZ.parse(config).channels[0].scale).toBeUndefined();
    });
    expect(await exists(s.key)).toBe(true);
  });

  describe("unit of the channel", () => {
    const createChannel = async (unit: string): Promise<channel.Key> => {
      const { key } = await client.channels.create({
        name: uniqueName("inlet"),
        dataType: "float64",
        virtual: true,
        unit,
      });
      return key;
    };

    /** Renders an input with a scale and a channel in psi, and drops the scale. */
    const dropScale = async (
      options?: RenderOptions,
    ): Promise<{ tsk: task.Task; key: channel.Key }> => {
      const s = await createScale(client);
      const key = await createChannel("psi");
      const tsk = await createTask({ scale: s.key, channel: key });
      await renderSection(tsk, options);
      await awaitEditableForm();
      await screen.findByLabelText("Scaled unit");
      expect(screen.queryByRole("button", { name: "Remove unit" })).toBeNull();
      await pickNoScale();
      return { tsk, key };
    };

    it("should offer to remove the unit that a scale leaves behind", async () => {
      const { key } = await dropScale();
      fireEvent.click(await screen.findByRole("button", { name: "Remove unit" }));
      await expect
        .poll(async () => (await createTestClient().channels.retrieve(key)).unit)
        .toBe("");
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Remove unit" })).toBeNull(),
      );
    });

    it("should not offer it for another channel", async () => {
      const { tsk } = await dropScale();
      await screen.findByRole("button", { name: "Remove unit" });
      const other = await createChannel("bar");
      await act(async () => {
        const path = String(channels.input0.channel).split(".");
        await client.tasks.dispatch(tsk.key, task.set({ path, value: other }));
      });
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Remove unit" })).toBeNull(),
      );
    });

    it("should leave the unit to a deploy when the port has one", async () => {
      await dropScale({ unit: "V" });
      await waitFor(() => expect(screen.queryByLabelText("Scaled unit")).toBeNull());
      expect(screen.queryByRole("button", { name: "Remove unit" })).toBeNull();
    });
  });

  it("should name a new scale after the planned channel and start it at the range", async () => {
    const as = createTestClient();
    const tsk = await createTask({});
    const name = uniqueName("inlet");
    planChannelNames(as, [[channels.input0.channel, name]], { key: tsk.key });
    await renderSection(tsk, { as, unit: "V", range: { lower: -5, upper: 5 } });
    await awaitEditableForm();
    await clickNewScale();
    const s = await awaitScaleOf(client, tsk.key);
    expect(s.name).toBe(name);
    expect(s.rawUnit).toBe("V");
    expect(s.curve).toMatchObject({ type: "map", raw: { lower: -5, upper: 5 } });
  });

  it("should name a new scale without the space at each end of the channel name", async () => {
    const as = createTestClient();
    const tsk = await createTask({});
    const name = uniqueName("inlet");
    planChannelNames(as, [[channels.input0.channel, ` ${name} `]], { key: tsk.key });
    await renderSection(tsk, { as });
    await awaitEditableForm();
    await clickNewScale();
    expect((await awaitScaleOf(client, tsk.key)).name).toBe(name);
  });

  it("should save the raw unit that the user gives when nobody knows it", async () => {
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await clickNewScale();
    commit("Raw unit", "mA");
    await expect
      .poll(async () => (await awaitScaleOf(client, tsk.key)).rawUnit)
      .toBe("mA");
  });

  it("should not ask for the raw unit when the input gives it", async () => {
    const tsk = await createTask({});
    await renderSection(tsk, { unit: "V" });
    await awaitEditableForm();
    await clickNewScale();
    expect(screen.queryByLabelText("Raw unit")).toBeNull();
  });

  it("should make a new scale for an input that has no name yet", async () => {
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await clickNewScale();
    const s = await awaitScaleOf(client, tsk.key);
    // The picker lists it beside "Create scale", so it needs a name of its own.
    expect(s.name).toMatch(/^Untitled( \(\d+\))?$/);
  });

  it("should delete a new scale that nobody edited once the input leaves it", async () => {
    const other = await createScale(client);
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await clickNewScale();
    const created = await awaitScaleOf(client, tsk.key);
    await pickScale(other.name);
    await waitFor(async () => expect(await exists(created.key)).toBe(false));
    expect(await exists(other.key)).toBe(true);
  });

  it("should delete a new scale only after the Core holds that the input left it", async () => {
    const as = createTestClient();
    const send = spyOnSend(as);
    const sent = () => send.mock.calls.map(([target]) => target);
    const tsk = await createTask({});
    await renderSection(tsk, { as });
    await awaitEditableForm();
    await clickNewScale();
    const created = await awaitScaleOf(client, tsk.key);
    await pickNoScale();
    await waitFor(() => expect(sent()).toContain("/scale/delete"));
    // The Core refuses to delete a scale that a task uses.
    expect(sent().lastIndexOf("/task/dispatch")).toBeLessThan(
      sent().indexOf("/scale/delete"),
    );
    await waitFor(async () => expect(await exists(created.key)).toBe(false));
  });

  it("should keep a new scale that the user edited", async () => {
    const other = await createScale(client);
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await clickNewScale();
    const created = await awaitScaleOf(client, tsk.key);
    commit("Scaled unit", "psi");
    await expect
      .poll(
        async () => (await createTestClient().scales.retrieve(created.key)).scaledUnit,
      )
      .toBe("psi");
    await pickScale(other.name);
    await waitFor(async () =>
      expect((await awaitScaleOf(client, tsk.key)).key).toBe(other.key),
    );
    await act(async () => {});
    expect(await exists(created.key)).toBe(true);
  });

  it("should keep a new scale that another task edits after the input leaves it", async () => {
    const other = await createScale(client);
    const tsk = await createTask({});
    await renderSection(tsk);
    await awaitEditableForm();
    await clickNewScale();
    const { key } = await awaitScaleOf(client, tsk.key);
    const user = await createTask({ scale: key });
    await pickScale(other.name);
    await waitFor(async () =>
      expect((await awaitScaleOf(client, tsk.key)).key).toBe(other.key),
    );
    const editor = createTestClient();
    await editor.scales.retrieve(key);
    await editor.scales.dispatch(
      key,
      scale.set({ path: ["scaledUnit"], value: "psi" }),
    );
    await client.tasks.delete(user.key);
    await waitFor(async () =>
      expect((await client.scales.retrieve({ key, includeUses: true })).uses).toEqual(
        [],
      ),
    );
    await act(async () => {});
    expect(await exists(key)).toBe(true);
  });

  it("should send an edit to the scale before a deploy", async () => {
    const s = await createScale(client);
    const tsk = await createTask({ scale: s.key });
    const onConfigure = vi.fn<OnConfigure>(async (_, config) => {
      const { scaledUnit } = await createTestClient().scales.retrieve(s.key);
      expect(scaledUnit).toBe("bar");
      return [config, 0];
    });
    const { container } = await renderSection(tsk, { onConfigure });
    await awaitEditableForm();
    await screen.findByLabelText("Scaled unit");
    commit("Scaled unit", "bar");
    await clickDeploy(container);
    await waitFor(() => expect(onConfigure).toHaveResolved());
  });

  it("should not deploy while the scale holds two points with one reading", async () => {
    const s = await createScale(client);
    const tsk = await createTask({ scale: s.key });
    const onConfigure = vi.fn<OnConfigure>(async (_, config) => [config, 0]);
    const { container } = await renderSection(tsk, { onConfigure });
    await awaitEditableForm();
    await screen.findByLabelText("Raw at point 1");
    commit("Raw at point 1", "10");
    expect(
      await screen.findByText("The two points must have different raw readings"),
    ).toBeTruthy();
    await clickDeploy(container);
    await act(async () => {});
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should warn when the scale takes another unit than the input", async () => {
    const s = await createScale(client, { rawUnit: "mA" });
    const tsk = await createTask({ scale: s.key });
    await renderSection(tsk, { unit: "V" });
    expect(
      await screen.findByText(`${s.name} takes mA, but this signal is in V`),
    ).toBeTruthy();
  });

  it("should not warn when nobody knows the unit of the input", async () => {
    const s = await createScale(client, { rawUnit: "mA", serialNumber: "88213" });
    const tsk = await createTask({ scale: s.key });
    await renderSection(tsk);
    expect(await screen.findByText("Serial number 88213")).toBeTruthy();
    expect(screen.queryByText(/but this signal is in/)).toBeNull();
  });

  it("should show the calibration and what else uses the scale", async () => {
    const due = Telem.Text.toUTCDay(TimeStamp.now()).sub(TimeSpan.days(3));
    const s = await createScale(client, { serialNumber: "88213", due });
    await createTask({ scale: s.key });
    const tsk = await createTask({ scale: s.key }, { scale: s.key }, { scale: s.key });
    await renderSection(tsk);
    expect(await screen.findByText("Serial number 88213")).toBeTruthy();
    expect(screen.getByText(/^Calibration was due/)).toBeTruthy();
    expect(
      screen.getByText("Shared with 2 other channels and 1 other task"),
    ).toBeTruthy();
  });

  it.each([
    ["widgets", "200.0 psi"],
    ["bar", "13.79 bar"],
  ])(
    "should show the newest value in the unit of its sample once the channel is in %s",
    async (unit, converted) => {
      const ch = await client.channels.create({
        name: uniqueName("inlet"),
        dataType: "float64",
        virtual: true,
        unit: "psi",
      });
      const tsk = await createTask({ channel: ch.key });
      await reportTaskRunning(client, tsk);
      await renderSection(tsk);
      await awaitEditableForm();
      // This writer stays in psi, as that of a task that did not restart yet.
      const writer = await client.openWriter([ch.key]);
      // The stream of the form can open after a write, so the value repeats.
      const awaitValue = async (value: number, text: string): Promise<void> =>
        await waitFor(async () => {
          await writer.write({ [ch.key]: value });
          expect(screen.getByLabelText("Value now").textContent).toBe(text);
        });
      try {
        await awaitValue(100, "100.0 psi");
        await act(
          async () => await client.channels.dispatch(ch.key, channel.setUnit({ unit })),
        );
        expect(screen.getByLabelText("Value now").textContent).toBe("100.0 psi");
        await awaitValue(200, converted);
      } finally {
        await writer.close();
      }
    },
  );

  describe("raw readings", () => {
    const rawPath = channels.input0.raw;

    /** Creates the channel of the values and the channel of the readings. */
    const createPair = async (
      virtual: boolean,
      unit = "psi",
      rawUnit = "V",
    ): Promise<[channel.Channel, channel.Channel]> => {
      const name = uniqueName("inlet");
      const [main, raw] = await client.channels.create([
        { name, dataType: "float64", virtual, unit },
        { name: `${name}_raw`, dataType: "float64", virtual, unit: rawUnit },
      ]);
      return [main, raw];
    };

    /** Writes the pair until the header shows the text of each label. */
    const awaitLive = async (
      [main, raw]: [channel.Channel, channel.Channel],
      [value, reading]: [number, number],
      texts: Record<string, string | undefined>,
    ): Promise<void> => {
      const writer = await client.openWriter({
        channels: [main.key, raw.key],
        arrivalTimed: !main.virtual,
      });
      try {
        // The stream of the form can open after a write, so the pair repeats.
        await waitFor(async () => {
          await writer.write({ [main.key]: value, [raw.key]: reading });
          for (const [label, text] of Object.entries(texts))
            expect(screen.queryByLabelText(label)?.textContent).toBe(text);
        });
      } finally {
        await writer.close();
      }
    };

    it("should save the raw readings only while the box is checked", async () => {
      const as = createTestClient();
      const tsk = await createTask({});
      planChannelNames(as, [[deep.present(channels.input0.raw).channel, "inlet_raw"]], {
        key: tsk.key,
      });
      await renderSection(tsk, { as, rawPath });
      await awaitEditableForm();
      const rawOf = async () => {
        await as.tasks.settled(tsk.key);
        const { config } = await createTestClient().tasks.retrieve({
          key: tsk.key,
          schemas,
        });
        return config.channels[0].raw;
      };
      const box = screen.getByRole("checkbox", { name: "Save raw reading" });
      expect(screen.queryByText("inlet_raw")).toBeNull();
      fireEvent.click(box);
      expect(await screen.findByText("inlet_raw")).toBeTruthy();
      await waitFor(async () => expect(await rawOf()).toEqual({ channel: 0 }));
      fireEvent.click(box);
      await waitFor(() => expect(screen.queryByText("inlet_raw")).toBeNull());
      await waitFor(async () => expect(await rawOf()).toBeUndefined());
    });

    it("should show why the read of the raw channel failed", async () => {
      const [main, raw] = await createPair(false);
      const tsk = await createTask({ channel: main.key, raw: { channel: raw.key } });
      // The client also reports the failure of its own background reads.
      const as = createTestClient({ onInternalError: () => {} });
      failRequests(
        as,
        (target, req) =>
          target === "/channel/retrieve" &&
          JSON.stringify(req).includes(String(raw.key)),
        new Error("the disk is gone"),
      );
      await renderSection(tsk, { as, rawPath });
      expect(await screen.findByText(/The disk is gone/)).toBeTruthy();
    });

    it("should give the channel back when the box is checked again", async () => {
      const [main, raw] = await createPair(false);
      const tsk = await createTask({ channel: main.key, raw: { channel: raw.key } });
      await renderSection(tsk, { rawPath });
      await screen.findByText(raw.name);
      const box = screen.getByRole("checkbox", { name: "Save raw reading" });
      fireEvent.click(box);
      await waitFor(() => expect(screen.queryByText(raw.name)).toBeNull());
      fireEvent.click(box);
      await screen.findByText(raw.name);
      await client.tasks.settled(tsk.key);
      const { config } = await createTestClient().tasks.retrieve({
        key: tsk.key,
        schemas,
      });
      expect(config.channels[0].raw).toEqual({ channel: raw.key });
    });

    it("should show the planned name of the channel of the readings", async () => {
      const as = createTestClient();
      const [main] = await createPair(false);
      const tsk = await createTask({ channel: main.key, raw: { channel: 0 } });
      planChannelNames(as, [[deep.present(channels.input0.raw).channel, "inlet_raw"]], {
        key: tsk.key,
      });
      await renderSection(tsk, { as, rawPath });
      expect(await screen.findByText("inlet_raw")).toBeTruthy();
    });

    it("should offer no raw readings where the task has no place for them", async () => {
      const tsk = await createTask({});
      await renderSection(tsk);
      await awaitEditableForm();
      expect(screen.queryByText("Save raw reading")).toBeNull();
    });

    it("should show them read-only to a user who cannot edit the task", async () => {
      const tsk = await createTask({ raw: { channel: 0 } });
      const viewer = await createTaskReadOnlyClient(client, [scale.TYPE_RESOURCE_ID]);
      planChannelNames(
        viewer,
        [[deep.present(channels.input0.raw).channel, "inlet_raw"]],
        {
          key: tsk.key,
        },
      );
      await renderSection(tsk, { as: viewer, rawPath });
      expect(await screen.findByText("inlet_raw")).toBeTruthy();
      expect(screen.queryByRole("checkbox")).toBeNull();
    });

    it.each([
      ["stored", false],
      ["virtual", true],
    ])(
      "should show the reading behind the value of a %s channel",
      async (_, virtual) => {
        const s = await createScale(client);
        const pair = await createPair(virtual);
        const [main, raw] = pair;
        const tsk = await createTask({
          scale: s.key,
          channel: main.key,
          raw: { channel: raw.key },
        });
        await reportTaskRunning(client, tsk);
        await renderSection(tsk, { rawPath, unit: "V" });
        await screen.findByLabelText("Scaled unit");
        await awaitLive(pair, [250, 5], {
          "Raw reading now": "5.000 V",
          "Value now": "250.0 psi",
          "Value after redeploy": undefined,
        });
      },
    );

    it.each([
      ["an input with no scale", "V", "V"],
      ["an input with no unit, on a channel with one", "psi", ""],
    ])("should show one number for %s", async (_, unit, rawUnit) => {
      const pair = await createPair(true, unit, rawUnit);
      const [main, raw] = pair;
      const tsk = await createTask({ channel: main.key, raw: { channel: raw.key } });
      await reportTaskRunning(client, tsk);
      await renderSection(tsk, { rawPath, unit: rawUnit });
      await awaitEditableForm();
      await awaitLive(pair, [5, 5], {
        "Raw reading now": undefined,
        "Value now": `5.000 ${unit}`,
      });
    });

    it.each([
      ["V", "5.000 V after redeploy"],
      ["", "5.000 psi after redeploy"],
    ])('should show what a redeploy makes of a reading in "%s"', async (unit, kept) => {
      const s = await createScale(client);
      const pair = await createPair(true);
      const [main, raw] = pair;
      const tsk = await createTask({
        scale: s.key,
        channel: main.key,
        raw: { channel: raw.key },
      });
      await reportTaskRunning(client, tsk, "stale");
      await renderSection(tsk, { rawPath, unit });
      await screen.findByLabelText("Scaled unit");
      await awaitLive(pair, [200, 5], {
        "Raw reading now": "5.000 V",
        "Value now": "200.0 psi",
        "Value after redeploy": "250.0 psi after redeploy",
      });
      await pickNoScale();
      await awaitLive(pair, [200, 5], { "Value after redeploy": kept });
    });

    it("should show a value that a redeploy gives only another unit", async () => {
      const s = await createScale(client, { scaledUnit: "BAR" });
      const pair = await createPair(true);
      const [main, raw] = pair;
      const tsk = await createTask({
        scale: s.key,
        channel: main.key,
        raw: { channel: raw.key },
      });
      await reportTaskRunning(client, tsk, "stale");
      await renderSection(tsk, { rawPath, unit: "V" });
      await screen.findByLabelText("Scaled unit");
      await awaitLive(pair, [250, 5], {
        "Value now": "250.0 psi",
        "Value after redeploy": "250.0 bar after redeploy",
      });
    });

    it.each<[string, [number, number], Record<string, string | undefined>]>([
      ["a value", [250, 5], { "Value now": "250.0 psi" }],
      ["NaN", [NaN, NaN], { "Value now": "NaN psi" }],
    ])("should not repeat %s that a redeploy keeps", async (_, samples, texts) => {
      const s = await createScale(client);
      const pair = await createPair(true);
      const [main, raw] = pair;
      const tsk = await createTask({
        scale: s.key,
        channel: main.key,
        raw: { channel: raw.key },
      });
      await reportTaskRunning(client, tsk, "stale");
      await renderSection(tsk, { rawPath, unit: "V" });
      await screen.findByLabelText("Scaled unit");
      await awaitLive(pair, samples, { ...texts, "Value after redeploy": undefined });
    });
  });

  it("should open the Library at the scale", async () => {
    const s = await createScale(client);
    const tsk = await createTask({ scale: s.key });
    await renderSection(tsk);
    fireEvent.click(await screen.findByRole("button", { name: "Open in the Library" }));
    await waitFor(() =>
      expect(screen.getByLabelText("Library item").textContent).toBe(s.key),
    );
  });

  it("should show the scale read-only to a user who cannot edit the task", async () => {
    const s = await createScale(client);
    const tsk = await createTask({ scale: s.key });
    const viewer = await createTaskReadOnlyClient(client, [scale.TYPE_RESOURCE_ID]);
    await renderSection(tsk, { as: viewer });
    expect(await screen.findByText("Scale by")).toBeTruthy();
    expect(screen.queryByLabelText("Scaled unit")).toBeNull();
    await openScalePicker();
    expect(screen.queryByPlaceholderText("Search scales...")).toBeNull();
  });
});
