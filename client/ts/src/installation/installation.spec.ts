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
  ["an update", async (client) => await client.installation.update("99.0.0")],
  [
    "the start of an update that waits",
    async (client) => await client.installation.resumeUpdate(),
  ],
  [
    "the end of an update that waits",
    async (client) => await client.installation.cancelUpdate(),
  ],
];

const UPDATE: installation.Update = {
  from: "0.63.0",
  to: "0.64.0",
  phase: "running",
  step: "download",
  whenIdle: false,
  undo: false,
  process: 412,
  started: TimeStamp.now(),
  updated: TimeStamp.now(),
};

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

  describe("toSentence", () => {
    it.each([
      ["the service did not stop in time", "The service did not stop in time."],
      ["Access is denied.", "Access is denied."],
      ["open /etc/synnax: no such file", "Open /etc/synnax: no such file."],
      [
        "nginx.exe is another program. Close it",
        "nginx.exe is another program. Close it.",
      ],
      ["/etc/synnax is not a folder\n", "/etc/synnax is not a folder."],
      ["", ""],
    ])("should show %j as %j", (error, sentence) => {
      expect(installation.toSentence(error)).toBe(sentence);
    });
  });

  describe("describeUpdate", () => {
    it("should name both versions, and what the update keeps", () => {
      const { message, detail } = installation.describeUpdate("0.63.0", "0.64.0");
      expect(message).toBe("Update from 0.63.0 to 0.64.0?");
      expect(detail).toContain("If the update fails, 0.63.0 comes back by itself.");
    });
  });

  describe("describeWait", () => {
    it.each<[installation.Activity[], string]>([
      [[], "Nothing is recording, so it starts soon"],
      [[writer], "Waits for Valve control"],
      [[writer, task("A", true)], "Waits for Valve control and A"],
      [
        [writer, task("A", true), task("B", true)],
        "Waits for Valve control and 2 more",
      ],
    ])("should name what the update waits for (%#)", (activities, words) => {
      expect(installation.describeWait(activities)).toBe(words);
    });
  });

  describe("listUpdateStages", () => {
    const list = (update: Partial<installation.Update>): string[] =>
      installation.listUpdateStages({ ...UPDATE, ...update }).map(({ label }) => label);

    it("should list the steps of an update", () => {
      expect(list({})).toEqual([
        "Get the new version and check its signature",
        "Stop the Core",
        "Install the new version",
        "Back up and update the settings",
      ]);
    });

    it("should add a step while the old version comes back", () => {
      expect(list({ step: "restore" }).slice(4)).toEqual(["Put 0.63.0 back"]);
    });

    it.each([
      ["0.62.1", "Put 0.62.1 and its settings back"],
      [undefined, "Put the earlier version and its settings back"],
    ])("should list the steps of an undo to %s", (to, put) => {
      expect(list({ undo: true, to, step: "stop" })).toEqual([
        "Stop the Core",
        put,
        "Start the Core",
      ]);
    });
  });

  describe("measureUpdate", () => {
    it.each<[Partial<installation.Update>, installation.UpdateProgress]>([
      [{}, { value: 12.5, label: "Step 1 of 4: getting the new version" }],
      [{ step: "stop" }, { value: 37.5, label: "Step 2 of 4: stopping the Core" }],
      [{ step: "restore" }, { value: 90, label: "Step 5 of 5: putting 0.63.0 back" }],
      [
        { undo: true, to: "0.62.1", step: "install" },
        { value: 50, label: "Step 2 of 3: installing 0.62.1" },
      ],
    ])("should tell how far the update %o is", (update, progress) => {
      expect(installation.measureUpdate({ ...UPDATE, ...update })).toEqual(progress);
    });
  });

  describe("describeUpdateFailure", () => {
    it.each<[Partial<installation.Update>, string]>([
      [{}, "Failed to update to 0.64.0"],
      // The updater did not read the version of a file.
      [{ to: undefined }, "Failed to update the Core"],
      [{ undo: true, to: "0.62.1" }, "Failed to go back to 0.62.1"],
      [{ undo: true, to: undefined }, "Failed to go back"],
    ])("should name what the update %o did not do", (update, message) => {
      const words = installation.describeUpdateFailure({ ...UPDATE, ...update });
      expect(words).toBe(message);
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
