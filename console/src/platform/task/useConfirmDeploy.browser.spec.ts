// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";

describe("useConfirmDeploy", () => {
  const client = createTestClient();

  // The Core refuses the check of a task that it does not store.
  it.each([
    { button: "Deploy", options: {} },
    { button: "Cancel", options: null },
  ])(
    "should ask when the check fails, and take $button",
    async ({ button, options }) => {
      const { result } = await renderModalOpener(
        Task.useConfirmDeploy,
        [client, [uuid.create()]],
        { client },
      );
      expect(await screen.findByText("Deploy without a check?")).toBeTruthy();
      fireEvent.click(findButton(button));
      await expect(result()).resolves.toEqual(options);
    },
  );

  describe("another unit", () => {
    /** Creates a stored task on a channel in psi whose port gives it volts. */
    const createRead = async (): Promise<[channel.Channel, task.Task]> => {
      const ch = await client.channels.create({
        name: uniqueName("inlet"),
        dataType: "float64",
        virtual: true,
      });
      await client.channels.dispatch(ch.key, channel.setUnit({ unit: "psi" }));
      const { key: rack } = await client.racks.create({ name: uniqueName("rack") });
      const { key: device } = await client.labjack.devices.create({
        rack,
        name: uniqueName("t7"),
        serial: Math.floor(Math.random() * 0xfffffffe) + 1,
        connection: "LJM_ctUSB",
        model: "t7",
      });
      const tsk = await client.tasks.create({
        name: uniqueName("read"),
        type: "labjack_read",
        config: {
          device,
          channels: [
            { key: "a", type: "analog", port: "AIN0", range: 10, channel: ch.key },
          ],
        },
      });
      return [ch, tsk];
    };

    it.each([
      { pick: "New samples are in V", correctUnits: false },
      { pick: "It was always V", correctUnits: true },
    ])("should ask which samples have it, and take $pick", async (entry) => {
      const [ch, tsk] = await createRead();
      const { result } = await renderModalOpener(
        Task.useConfirmDeploy,
        [client, [tsk.key]],
        { client },
      );
      expect(await screen.findByText("Change the unit of a channel?")).toBeTruthy();
      expect(screen.getByText(`${ch.name} goes from psi to V.`)).toBeTruthy();
      fireEvent.click(screen.getByText(entry.pick));
      fireEvent.click(findButton("Deploy"));
      await expect(result()).resolves.toEqual({ correctUnits: entry.correctUnits });
    });

    it("should not ask when nothing changes", async () => {
      const [ch, tsk] = await createRead();
      await client.channels.dispatch(ch.key, channel.setUnit({ unit: "V" }));
      const { result } = await renderModalOpener(
        Task.useConfirmDeploy,
        [client, [tsk.key]],
        { client },
      );
      await expect(result()).resolves.toEqual({});
    });
  });
});
