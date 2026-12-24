// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { pretendSnapshot } from "@/native/testutil";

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

const ask = (
  question: Core.Question,
  activities: installation.Activity[],
): installation.Prompt =>
  Core.describeQuestion(
    question,
    pretendSnapshot("running", { state: { activities } }),
  );

describe("questions", () => {
  describe("Core.describeQuestion", () => {
    it.each<[Core.Question, installation.Activity[], string]>([
      ["stop", [], "Stop the Core?"],
      ["stop", [writer], "Stop 1 recording and the Core?"],
      ["stop", [writer, task("A", true)], "Stop 2 recordings and the Core?"],
      ["restart", [], "Restart the Core?"],
      ["restart", [writer], "Interrupt 1 recording to restart the Core?"],
    ])("should count what a %s interrupts", (question, activities, message) => {
      expect(ask(question, activities).message).toBe(message);
    });

    it.each<Core.Question>(["stop", "restart"])(
      "should say how many tasks stay stopped after a %s",
      (question) => {
        const on = [task("A", true), writer];
        expect(ask(question, on).detail).not.toContain("After that");
        const one = [...on, task("B", false)];
        expect(ask(question, one).detail).toContain(
          "After that, one task stays stopped until someone starts it.",
        );
        const two = [...one, task("C", false)];
        expect(ask(question, two).detail).toContain(
          "After that, 2 tasks stay stopped until someone starts them.",
        );
      },
    );

    it("should not promise that a client writer comes back after a restart", () => {
      const { detail } = ask("restart", [writer]);
      expect(detail).toBe("Recording stops when the Core restarts.");
    });

    it("should say who can start a Core that the tool stops", () => {
      expect(ask("stop", []).detail).toContain(
        "only an administrator can start it again",
      );
    });
  });

  describe("Core.canAsk", () => {
    it("should ask to stop or restart only a Core that runs", () => {
      const running = pretendSnapshot("running");
      const stopped = pretendSnapshot("stopped");
      expect(Core.canAsk("stop", running)).toBe(true);
      expect(Core.canAsk("restart", running)).toBe(true);
      expect(Core.canAsk("stop", stopped)).toBe(false);
      expect(Core.canAsk("restart", stopped)).toBe(false);
    });

    it("should ask for a port only when another program holds it", () => {
      expect(Core.canAsk("port", pretendSnapshot("failed"))).toBe(true);
      const cause = { type: "disk_full", message: "raw" } as const;
      const full = pretendSnapshot("failed", { state: { cause } });
      expect(Core.canAsk("port", full)).toBe(false);
      expect(Core.canAsk("port", pretendSnapshot("running"))).toBe(false);
    });
  });
});
