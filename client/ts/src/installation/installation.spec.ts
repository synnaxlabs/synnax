// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { AccessDeniedError, NotFoundError, type Synnax } from "@/index";
import { installation } from "@/installation";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const client = createTestClient();

const task = (name: string, autoStart: boolean): installation.Activity => ({
  type: "task",
  name,
  started: TimeStamp.now(),
  autoStart,
});

const writer: installation.Activity = {
  type: "writer",
  name: "Valve control",
  started: TimeStamp.now(),
};

// The Core of these specs starts from a terminal, so it is no service.
const REFUSED: [string, (client: Synnax) => Promise<unknown>][] = [
  ["the log", async (client) => await client.installation.retrieveLog()],
  ["a support file", async (client) => await client.installation.retrieveSupportFile()],
  ["a restart", async (client) => await client.installation.restart()],
];

describe("installation", () => {
  it("should return null for a Core that does not run as a service", async () => {
    await expect(client.installation.retrieve()).resolves.toBeNull();
  });

  it.each(REFUSED)("should refuse %s of such a Core", async (_, call) => {
    await expect(call(client)).rejects.toThrow(NotFoundError);
  });

  it.each([
    ["the state", async (client: Synnax) => await client.installation.retrieve()],
    ...REFUSED,
  ])("should refuse %s to a user that can only read it", async (_, call) => {
    const reader = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [installation.RESOURCE_ID],
      actions: ["retrieve"],
    });
    await expect(call(reader)).rejects.toThrow(AccessDeniedError);
  });

  describe("countRecordings", () => {
    it.each<[installation.Activity[], string]>([
      [[], "0 recordings"],
      [[writer], "1 recording"],
      [[writer, task("A", true)], "2 recordings"],
    ])("should count in words (%#)", (activities, words) => {
      expect(installation.countRecordings(activities)).toBe(words);
    });
  });

  describe("describeRestart", () => {
    it.each<[installation.Activity[], string, string]>([
      [[], "Restart the Core?", "The Core is away for a moment."],
      [
        [writer],
        "Interrupt 1 recording to restart the Core?",
        "Recording stops when the Core restarts.",
      ],
      [
        [writer, task("A", true), task("B", false)],
        "Interrupt 3 recordings to restart the Core?",
        "Recording stops when the Core restarts. After that, one task stays stopped until someone starts it.",
      ],
      [
        [task("A", false), task("B", false)],
        "Interrupt 2 recordings to restart the Core?",
        "Recording stops when the Core restarts. After that, 2 tasks stay stopped until someone starts them.",
      ],
    ])("should say what a restart interrupts (%#)", (activities, message, detail) => {
      expect(installation.describeRestart(activities)).toEqual({ message, detail });
    });
  });

  describe("describeDiskFull", () => {
    it("should say what to do, and name the folder on the full disk", () => {
      const { message, detail } = installation.describeDiskFull({ data: "/data" });
      expect(message).toBe("Data is not being saved");
      expect(detail).toContain("The disk that holds `/data` is full.");
    });
  });

  describe("describeStop", () => {
    it.each<[installation.Activity[], string]>([
      [[], "Stop the Core?"],
      [[writer], "Stop 1 recording and the Core?"],
      [[writer, task("A", true)], "Stop 2 recordings and the Core?"],
    ])("should count what a stop interrupts (%#)", (activities, message) => {
      expect(installation.describeStop(activities).message).toBe(message);
    });
  });
});
