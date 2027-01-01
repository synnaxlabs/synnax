// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";

const FIX = "Give each its own channel, or switch one off, then deploy the task.";

const expectSharedChannel = (
  result: z.ZodSafeParseResult<unknown>,
  field: string,
  message = `channel1 and channel2 both use one channel. ${FIX}`,
): void => {
  expect(result.error?.issues).toEqual([
    expect.objectContaining({ path: [0, field], message }),
    expect.objectContaining({ path: [1, field], message }),
  ]);
};

describe("Hardware Task Types", () => {
  describe("Channel Validation", () => {
    const channelZ = z.object({ disabled: z.boolean(), key: z.string() });
    const readChannelZ = channelZ.extend({
      channel: z.number(),
      name: z.string().default(""),
    });
    const writeChannelZ = channelZ.extend({
      cmdChannel: z.number(),
      stateChannel: z.number(),
      cmdChannelName: z.string().default(""),
      stateChannelName: z.string().default(""),
    });
    const ZERO_CHANNEL = { disabled: false, key: "" };
    const ZERO_READ_CHANNEL = { ...ZERO_CHANNEL, channel: 0, name: "" };
    const ZERO_WRITE_CHANNEL = { ...ZERO_CHANNEL, ...Task.WRITE_CHANNEL_OVERRIDE };
    const channelsArrayZ = z.array(channelZ).check(Task.validateChannels);
    const readChannelsArrayZ = z
      .array(readChannelZ)
      .check(Task.validateReadChannels(({ key }) => key));
    const writeChannelsArrayZ = z
      .array(writeChannelZ)
      .check(Task.validateWriteChannels(({ key }) => key));

    describe("validateChannels", () => {
      it("should report errors for duplicate channel keys", () => {
        const channels: z.infer<typeof channelZ>[] = [
          { ...ZERO_CHANNEL, key: "duplicate" },
          { ...ZERO_CHANNEL, key: "duplicate" },
        ];

        const result = channelsArrayZ.safeParse(channels);

        expect(result.success).toBe(false);
        if (!result.success) {
          expect(result.error.issues.length).toBe(2); // Two issues - one for each duplicate key
          expect(
            result.error.issues.some(
              (issue) =>
                issue.message === "Key duplicate is used for multiple channels",
            ),
          ).toBe(true);
        }
      });

      it("should not report errors for valid channels", () => {
        const channels: z.infer<typeof channelZ>[] = [
          { ...ZERO_CHANNEL, key: "channel1" },
          { ...ZERO_CHANNEL, key: "channel2" },
        ];

        const result = channelsArrayZ.safeParse(channels);

        expect(result.success).toBe(true);
      });
    });

    describe("validateEnabledChannel", () => {
      const enabledArrayZ = z.array(channelZ).check(Task.validateEnabledChannel);

      it("should reject an empty list", () => {
        const issues = enabledArrayZ.safeParse([]).error?.issues;
        expect(issues).toEqual([
          expect.objectContaining({
            path: [],
            message: "At least one enabled channel is required",
          }),
        ]);
      });

      it("should reject a list whose channels are all disabled", () => {
        const issues = enabledArrayZ.safeParse([{ ...ZERO_CHANNEL, disabled: true }])
          .error?.issues;
        expect(issues).toEqual([
          expect.objectContaining({
            message: "At least one enabled channel is required",
          }),
        ]);
      });

      it("should accept a list with one enabled channel", () => {
        const channels = [
          { disabled: true, key: "a" },
          { disabled: false, key: "b" },
        ];
        expect(enabledArrayZ.safeParse(channels).success).toBe(true);
      });
    });

    describe("validateReadChannels", () => {
      it("should report errors for duplicate channel values", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 1 },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 1 },
        ];

        expectSharedChannel(readChannelsArrayZ.safeParse(channels), "channel");
      });

      it("should say when two channels with one name share a channel", () => {
        const samePortZ = z
          .array(readChannelZ)
          .check(Task.validateReadChannels(() => "ai0"));
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 1 },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 1 },
        ];
        expectSharedChannel(
          samePortZ.safeParse(channels),
          "channel",
          `Two entries for ai0 use one channel. ${FIX}`,
        );
      });

      it("should let a disabled channel share a channel", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 1 },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 1, disabled: true },
        ];
        expect(readChannelsArrayZ.safeParse(channels).success).toBe(true);
      });

      it("should report duplicate channel values on channels with names", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 1, name: "a" },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 1, name: "b" },
        ];
        const issues = readChannelsArrayZ.safeParse(channels).error?.issues;
        expect(issues?.map(({ path }) => path)).toEqual([
          [0, "channel"],
          [1, "channel"],
        ]);
      });

      it("should not report errors for valid read channels", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 1 },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 2 },
        ];

        const result = readChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(true);
      });

      it("should ignore channel value 0", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", channel: 0 },
          { ...ZERO_READ_CHANNEL, key: "channel2", channel: 0 },
        ];

        const result = readChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(true);
      });

      it("should report errors for duplicate channel names", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          {
            ...ZERO_READ_CHANNEL,
            key: "channel1",
            channel: 1,
            name: "temp",
          },
          {
            ...ZERO_READ_CHANNEL,
            key: "channel2",
            channel: 2,
            name: "temp",
          },
        ];

        const result = readChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(false);
        if (!result.success)
          expect(
            result.error.issues.some(
              (issue) => issue.message === "Name temp is used for multiple channels",
            ),
          ).toBe(true);
      });

      it("should let the names of new channels share a folder", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", name: "engine." },
          { ...ZERO_READ_CHANNEL, key: "channel2", name: "engine." },
        ];
        expect(readChannelsArrayZ.safeParse(channels).success).toBe(true);
      });

      it("should report two paths with the same folder and name", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          { ...ZERO_READ_CHANNEL, key: "channel1", name: "engine.temp" },
          { ...ZERO_READ_CHANNEL, key: "channel2", name: "engine.temp" },
        ];
        const message = "Name engine.temp is used for multiple channels";
        expect(readChannelsArrayZ.safeParse(channels).error?.issues).toEqual([
          expect.objectContaining({ path: [0, "name"], message }),
          expect.objectContaining({ path: [1, "name"], message }),
        ]);
      });

      it("should ignore empty channel names", () => {
        const channels: z.infer<typeof readChannelZ>[] = [
          {
            ...ZERO_READ_CHANNEL,
            key: "channel1",
            channel: 1,
            name: "",
          },
          {
            ...ZERO_READ_CHANNEL,
            key: "channel2",
            channel: 1,
            name: "",
          },
        ];

        const result = readChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(false);
        if (!result.success) {
          expect(result.error.issues.length).toBe(2);
          expect(
            result.error.issues.every((issue) => !issue.message.startsWith("Name")),
          ).toBe(true);
        }
      });
    });

    describe("validateWriteChannels", () => {
      it("should let the names of new channels share a folder", () => {
        const names = { cmdChannelName: "engine.", stateChannelName: "engine." };
        const channels: z.infer<typeof writeChannelZ>[] = [
          { ...ZERO_WRITE_CHANNEL, key: "channel1", ...names },
          { ...ZERO_WRITE_CHANNEL, key: "channel2", ...names },
        ];
        expect(writeChannelsArrayZ.safeParse(channels).success).toBe(true);
      });

      it("should report errors for duplicate cmd channels", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 2,
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 1,
            stateChannel: 3,
          },
        ];

        expectSharedChannel(writeChannelsArrayZ.safeParse(channels), "cmdChannel");
      });

      it("should report errors for duplicate state channels", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 3,
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 2,
            stateChannel: 3,
          },
        ];

        expectSharedChannel(writeChannelsArrayZ.safeParse(channels), "stateChannel");
      });

      it("should report a channel that is both the command and the state", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          { ...ZERO_WRITE_CHANNEL, key: "channel1", cmdChannel: 1, stateChannel: 1 },
        ];
        const message =
          "channel1 uses one channel for its command and its state. " +
          "Give each its own channel, then deploy the task.";
        expect(writeChannelsArrayZ.safeParse(channels).error?.issues).toEqual([
          expect.objectContaining({ path: [0, "cmdChannel"], message }),
          expect.objectContaining({ path: [0, "stateChannel"], message }),
        ]);
      });

      it("should let a disabled channel share a channel", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          { ...ZERO_WRITE_CHANNEL, key: "channel1", cmdChannel: 1 },
          { ...ZERO_WRITE_CHANNEL, key: "channel2", cmdChannel: 1, disabled: true },
        ];
        expect(writeChannelsArrayZ.safeParse(channels).success).toBe(true);
      });

      it("should not report errors for valid write channels", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 2,
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 3,
            stateChannel: 4,
          },
        ];

        const result = writeChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(true);
      });

      it("should ignore channel values of 0", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 0,
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 0,
            stateChannel: 0,
          },
        ];

        const result = writeChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(true);
      });

      it("should report errors for duplicate cmd channel names", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 2,
            cmdChannelName: "cmd",
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 3,
            stateChannel: 4,
            cmdChannelName: "cmd",
          },
        ];

        const result = writeChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(false);
        if (!result.success)
          expect(
            result.error.issues.some(
              (issue) => issue.message === "Name cmd is used for multiple channels",
            ),
          ).toBe(true);
      });

      it("should report errors for duplicate state channel names", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 2,
            stateChannelName: "state",
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 3,
            stateChannel: 4,
            stateChannelName: "state",
          },
        ];

        const result = writeChannelsArrayZ.safeParse(channels);

        expect(result.success).toBe(false);
        if (!result.success)
          expect(
            result.error.issues.some(
              (issue) => issue.message === "Name state is used for multiple channels",
            ),
          ).toBe(true);
      });

      it("should check every field of a channel whose cmd name is new", () => {
        const channels: z.infer<typeof writeChannelZ>[] = [
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel1",
            cmdChannel: 1,
            stateChannel: 2,
            cmdChannelName: "cmd1",
            stateChannelName: "state",
          },
          {
            ...ZERO_WRITE_CHANNEL,
            key: "channel2",
            cmdChannel: 1,
            stateChannel: 2,
            cmdChannelName: "cmd2",
            stateChannelName: "state",
          },
        ];
        const issues = writeChannelsArrayZ.safeParse(channels).error?.issues;
        expect(issues?.map(({ path }) => path)).toEqual([
          [0, "cmdChannel"],
          [1, "cmdChannel"],
          [0, "stateChannelName"],
          [1, "stateChannelName"],
          [0, "stateChannel"],
          [1, "stateChannel"],
        ]);
      });

      it("should accept channels that have no channel fields", () => {
        const noChannelsArrayZ = z
          .array(channelZ)
          .check(Task.validateWriteChannels(({ key }) => key));
        const channels = [
          { ...ZERO_CHANNEL, key: "channel1" },
          { ...ZERO_CHANNEL, key: "channel2" },
        ];
        expect(noChannelsArrayZ.safeParse(channels).success).toBe(true);
      });

      it("should check channels with channel fields next to channels with none", () => {
        const mixedArrayZ = z
          .array(z.union([writeChannelZ, channelZ]))
          .check(Task.validateWriteChannels(({ key }) => key));
        const channels = [
          { ...ZERO_CHANNEL, key: "generated" },
          { ...ZERO_WRITE_CHANNEL, key: "channel1", cmdChannelName: "cmd" },
          { ...ZERO_WRITE_CHANNEL, key: "channel2", cmdChannelName: "cmd" },
        ];
        const issues = mixedArrayZ.safeParse(channels).error?.issues;
        expect(issues).toEqual(
          expect.arrayContaining([
            expect.objectContaining({
              message: "Name cmd is used for multiple channels",
            }),
          ]),
        );
      });
    });
  });
});
