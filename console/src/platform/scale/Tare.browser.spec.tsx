// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  opcua,
  type task,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Form } from "@synnaxlabs/lyra/form";
import { type Clock, ClockProvider } from "@synnaxlabs/lyra/hooks";
import type { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scale } from "@/platform/scale";
import {
  answerNextCommand,
  awaitTare,
  renderInTaskFormWithClient,
} from "@/platform/task/testutil";
import { CaptureStatuses } from "@/testutil";

const { input0 } = deep.path<{ config: opcua.ReadConfig }>().config.channels;

const client = createTestClient();
const rack = await client.racks.create({ name: uniqueName("rack") });

const createChannel = async (dataType = "float64"): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("load"),
    dataType,
    virtual: true,
    unit: "kN",
  });

const createTask = async (): Promise<task.Task> =>
  await rack.createTask({ name: uniqueName("task"), type: "opc_read", config: {} });

interface RenderOptions extends Partial<Pick<opcua.ReadChannel, "raw">> {
  unit?: string;
  taskKey?: task.Key;
  tare?: Partial<task.Tare>;
  running?: boolean;
  drifted?: boolean;
  tareable?: boolean;
  skipped?: boolean;
  mode?: Form.Mode;
  clock?: Clock;
  onStatuses?: (statuses: Status.NotificationSpec[]) => void;
}

/** Renders the scaling of an input that reads into the channel. */
const renderSection = async (
  { key: channel }: channel.Channel,
  {
    unit = "kN",
    taskKey,
    tare,
    running = true,
    drifted = false,
    tareable = true,
    skipped,
    mode,
    raw,
    clock = () => TimeStamp.now(),
    onStatuses = () => {},
  }: RenderOptions = {},
) =>
  await renderInTaskFormWithClient(
    <ClockProvider value={clock}>
      <Scale.Section
        path={input0.scale}
        rawPath={input0.raw}
        channelPath={input0.channel}
        unit={unit}
        scales={[]}
        tareable={tareable}
        skipped={skipped}
      />
      <CaptureStatuses onStatuses={onStatuses} />
    </ClockProvider>,
    {
      client,
      mode,
      values: {
        key: taskKey,
        configHash: "new",
        tares:
          tare == null
            ? []
            : [{ channel, offset: 0, input: "", time: TimeStamp.now(), ...tare }],
        status: { details: { running, configHash: drifted ? "old" : "new" } },
        config: opcua.readConfigZ.parse({
          channels: [
            { key: "input0", nodeName: "Load", nodeId: "NS=2;I=1", channel, raw },
          ],
        }),
      },
    },
  );

const findButton = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("button", { name });

describe("Scale.Section tare", () => {
  it("should tare the channel of the input", async () => {
    const ch = await createChannel();
    const { key: taskKey } = await createTask();
    const args = await awaitTare(client, taskKey, async () => {
      await renderSection(ch, { taskKey });
      fireEvent.click(await findButton("Tare"));
    });
    expect(args).toEqual({ keys: [ch.key] });
    expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
  });

  it("should show the offset and its time until the user clears it", async () => {
    const ch = await createChannel();
    const tsk = await createTask();
    const { answered } = await answerNextCommand(client, tsk, { type: "clear_tare" });
    const time = TimeStamp.now();
    // Midnight can pass after the tare, so the clock stays at its time.
    await renderSection(ch, {
      taskKey: tsk.key,
      tare: { offset: 0.4123, time },
      clock: () => time,
    });
    const clock = Telem.Text.formatTime(time, TimeSpan.MINUTE);
    expect(
      await screen.findByText(`0.4123 kN reads as 0, tared at ${clock}`),
    ).toBeTruthy();
    fireEvent.click(await findButton("Clear"));
    expect((await answered).args).toEqual({ keys: [ch.key] });
  });

  it("should show why the Driver did not clear the tare", async () => {
    const ch = await createChannel();
    const tsk = await createTask();
    const description =
      "The Core did not answer, so the change may or may not be saved.";
    const { answered } = await answerNextCommand(client, tsk, {
      type: "clear_tare",
      variant: "error",
      message: "Failed to clear the tare",
      description,
    });
    let statuses: Status.NotificationSpec[] = [];
    await renderSection(ch, {
      taskKey: tsk.key,
      tare: { offset: 1 },
      onStatuses: (next) => (statuses = next),
    });
    fireEvent.click(await findButton("Clear"));
    await answered;
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({ message: "Failed to clear the tare", description }),
      ),
    );
  });

  it("should give the day of a tare from another day", async () => {
    const now = TimeStamp.now();
    const time = now.sub(TimeSpan.days(3));
    await renderSection(await createChannel(), {
      tare: { offset: 12, time },
      clock: () => now,
    });
    const day = Telem.Text.formatDate(time, now);
    const clock = Telem.Text.formatTime(time, TimeSpan.MINUTE);
    expect(
      await screen.findByText(`12.00 kN reads as 0, tared on ${day} at ${clock}`),
    ).toBeTruthy();
  });

  it.each<[string, RenderOptions]>([
    ["while the task has an edit", { drifted: true }],
    ["when only the channel has one", { unit: "" }],
  ])("should show the offset with no unit %s", async (_, options) => {
    await renderSection(await createChannel(), { ...options, tare: { offset: 12 } });
    expect(await screen.findByText(/^12\.00 reads as 0/)).toBeTruthy();
  });

  it.each<[string, RenderOptions]>([
    ["while the task is stopped", { running: false }],
    ["a channel that the task skips", { skipped: true }],
  ])("should clear but not tare %s", async (_, options) => {
    await renderSection(await createChannel(), { ...options, tare: { offset: 1 } });
    expect((await findButton("Tare")).getAttribute("aria-disabled")).toBe("true");
    expect((await findButton("Clear")).getAttribute("aria-disabled")).not.toBe("true");
  });

  it("should show only the offset to a user who cannot edit the task", async () => {
    await renderSection(await createChannel(), {
      mode: "preview",
      tare: { offset: 1 },
    });
    expect(await screen.findByText(/^1\.000 kN reads as 0/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Tare" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
  });

  it.each([
    ["a channel of integers", { dataType: "int32", tareable: true }],
    ["a task that cannot tare", { dataType: "float64", tareable: false }],
  ])("should offer no tare for %s", async (_, { dataType, tareable }) => {
    const ch = await createChannel(dataType);
    // The name of the channel shows once the section holds its data type.
    await renderSection(ch, { tareable, raw: { channel: ch.key } });
    expect(await screen.findByText(ch.name)).toBeTruthy();
    expect(screen.queryByText("Tare")).toBeNull();
  });

  it.each<[string, string, number, string | undefined]>([
    ["keep the tare when a redeploy changes nothing", "kN", 250, undefined],
    ["keep the tare when a redeploy changes the unit", "lbf", 250, "240.0 lbf"],
    ["drop the tare when a redeploy removes the scale", "kN", 5, "5.000 kN"],
  ])("should %s", async (_, unit, reading, next) => {
    const [ch, raw] = [await createChannel(), await createChannel()];
    await renderSection(ch, {
      unit,
      raw: { channel: raw.key },
      drifted: true,
      tare: { offset: 10 },
    });
    const writer = await client.openWriter([ch.key, raw.key]);
    try {
      // The stream of the form can open after a write, so the pair repeats.
      await waitFor(async () => {
        await writer.write({ [ch.key]: 240, [raw.key]: reading });
        expect(screen.getByLabelText("Raw reading now")).toBeTruthy();
        expect(screen.queryByLabelText("Value after redeploy")?.textContent).toBe(
          next && `${next} after redeploy`,
        );
      });
    } finally {
      await writer.close();
    }
  });
});
