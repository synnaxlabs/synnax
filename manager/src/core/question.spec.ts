// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client/installation/internal";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import {
  PRETEND_GO_BACK,
  PRETEND_SETTINGS,
  pretendMove,
  pretendOlder,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";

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
      ["uninstall", [], "Uninstall the Core?"],
      ["uninstall", [writer], "Stop 1 recording and uninstall the Core?"],
      [
        "uninstall",
        [writer, task("A", true)],
        "Stop 2 recordings and uninstall the Core?",
      ],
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

    it("should name both versions of an update, and what the backup leaves out", () => {
      const update = pretendUpdate({ phase: "waiting", to: "0.65.0" });
      const snapshot = pretendSnapshot("running", {
        state: { activities: [] },
        snapshot: { latest: "0.64.0", update },
      });
      const { message, detail } = Core.describeQuestion("update", snapshot);
      expect(message).toBe("Update from 0.63.0 to 0.64.0?");
      expect(detail).toBe(
        "The Core backs up its settings, users, and channels first. If the update fails, 0.63.0 comes back by itself. The backup does not include recorded data, which stays where it is.",
      );
      expect(Core.describeQuestion("resume_update", snapshot).message).toBe(
        "Update from 0.63.0 to 0.65.0?",
      );
    });

    it.each<Core.Question>(["update", "update_file", "resume_update"])(
      "should first say what an update interrupts for %s",
      (question) => {
        expect(ask(question, [writer, task("A", false)]).detail).toMatch(
          /^An update now interrupts 2 recordings\. After that, one task stays stopped/,
        );
      },
    );

    it("should not say that an update interrupts a Core that is stopped", () => {
      const stopped = pretendSnapshot("stopped", { state: { activities: [writer] } });
      const { detail } = Core.describeQuestion("update", stopped);
      expect(detail).not.toContain("interrupts");
    });

    it("should not count the recordings of a Core that crashed to uninstall it", () => {
      // A Core that crashes leaves the activities of its last state.
      const crashed = pretendSnapshot("crashed", { state: { activities: [writer] } });
      const { message } = Core.describeQuestion("uninstall", crashed);
      expect(message).toBe("Uninstall the Core?");
    });

    it("should name the file of an update, and that it needs a signature", () => {
      const snapshot = pretendSnapshot("running", {
        state: { activities: [] },
        snapshot: { file: "core.exe" },
      });
      expect(Core.describeQuestion("update_file", snapshot).detail).toMatch(
        /^`core\.exe` installs only with the signature of Synnax\./,
      );
    });

    describe("move", () => {
      const askMove = (
        condition: Core.Condition,
        activities: installation.Activity[] = [],
        state: Partial<installation.State> = {},
      ): installation.Prompt =>
        Core.describeQuestion(
          "move",
          pretendSnapshot(condition, {
            state: { activities, ...state },
            snapshot: { folder: "/Volumes/Data/Synnax Core" },
          }),
        );

      it("should say when the recordings stop, and what stays stopped", () => {
        expect(askMove("running", [writer, task("A", false)])).toEqual({
          message: "Interrupt 2 recordings to move the data?",
          detail:
            "The Core copies 48 GB of data to `/Volumes/Data/Synnax Core` while it records. Recording stops at the end, when the Core restarts. After that, one task stays stopped until someone starts it. The old folder stays until you delete it.",
        });
      });

      it("should still say that a Core that records nothing restarts", () => {
        expect(askMove("running")).toEqual({
          message: "Move the data?",
          detail:
            "The Core copies 48 GB of data to `/Volumes/Data/Synnax Core` while it works, then restarts to use it. The old folder stays until you delete it.",
        });
      });

      it.each<[Core.Condition, string]>([
        ["held", ""],
        ["stopped", ", then starts with the new folder"],
        ["crashed", ", then starts with the new folder"],
        ["failed", ", then starts with the new folder"],
      ])("should tell whether a Core that is %s starts at the end", (c, end) => {
        expect(askMove(c, [writer], { disk: undefined })).toEqual({
          message: "Move the data?",
          detail: `The Core copies its data to \`/Volumes/Data/Synnax Core\`${end}. The old folder stays until you delete it.`,
        });
      });
    });

    describe("go back", () => {
      const askGoBack = (
        goBack: Partial<installation.GoBack>,
        settings: installation.Settings = PRETEND_SETTINGS,
      ): installation.Prompt =>
        Core.describeQuestion(
          "go_back",
          pretendSnapshot("running", {
            state: { goBack: { ...PRETEND_GO_BACK, ...goBack }, settings },
          }),
        );
      const time = PRETEND_GO_BACK.created.toString("dateTime", "local");

      it("should say which changes are lost, and that recorded data stays", () => {
        expect(askGoBack({})).toEqual({
          message: "Go back to 0.62.1?",
          detail: `The changes to settings, users, and channels since the update on ${time} are lost. Recorded data stays where it is.`,
        });
      });

      it("should say when recorded data is lost too", () => {
        const { detail } = askGoBack({ losesTelemetry: true });
        expect(detail).toBe(
          `Everything recorded since the update on ${time} is lost, and so are the changes to settings, users, and channels.`,
        );
      });

      it("should say when the earlier version does not have the tool", () => {
        expect(askGoBack({ removesTool: true }).detail).toMatch(
          / Version 0\.62\.1 does not have this tool, so the icon and this window go away\.$/,
        );
      });

      it.each([
        [
          "one network",
          { port: 9090, networks: "10.0.4.0/22", encrypted: true },
          "It also ignores the networks in the settings, so computers on every network can connect.",
        ],
        [
          "what only the file tells",
          undefined,
          "It also ignores each limit to some networks in the settings file, so computers on every network can then connect.",
        ],
      ])(
        "should warn that a version without the tool ignores %s",
        (_, listener, warning) => {
          const settings = { ...PRETEND_SETTINGS, listener };
          expect(askGoBack({ removesTool: true }, settings).detail).toContain(warning);
          expect(askGoBack({}, settings).detail).not.toContain(warning);
        },
      );
    });
  });

  describe("Core.describeOlderQuestion", () => {
    const askOlder = (
      data: Partial<installation.OlderData>,
      activities: installation.Activity[],
      empty: boolean,
    ): installation.Prompt | null =>
      Core.describeOlderQuestion(
        pretendOlder(data),
        pretendSnapshot("running", { state: { activities } }),
        empty,
      );

    it("should not ask when nothing ends and nothing stays behind", () => {
      expect(askOlder({ running: false }, [], true)).toBeNull();
    });

    it("should say that the older Core stops, and until when nothing records", () => {
      expect(askOlder({}, [], true)).toEqual({
        message: "Stop the older Core and use its data?",
        detail:
          "The older Core stops now, and what it records ends. This Core takes over once it has copied all 48 GB.",
      });
      expect(askOlder({ size: undefined }, [], true)?.detail).toMatch(
        /once it has copied the data\.$/,
      );
    });

    it("should say what stays behind of a Core that somebody uses", () => {
      expect(askOlder({ running: false }, [], false)).toEqual({
        message: "Use the older data?",
        detail:
          "What this Core recorded stays behind in `/Library/Application Support/synnax-core/data`, with its users, channels, and tasks.",
      });
    });

    it("should first name the recordings of this Core, and still name the older one", () => {
      const prompt = askOlder({}, [writer], false);
      expect(prompt?.message).toBe("Interrupt 1 recording to use the older data?");
      expect(prompt?.detail).toMatch(/^The older Core stops now.*stays behind in/);
    });
  });

  describe("Core.listInterrupted", () => {
    it("should list the recordings of a Core that runs", () => {
      const running = pretendSnapshot("running", { state: { activities: [writer] } });
      expect(Core.listInterrupted(running)).toEqual([writer]);
    });

    it("should list the tasks that stay stopped first", () => {
      const activities = [writer, task("A", true), task("B", false)];
      const running = pretendSnapshot("running", { state: { activities } });
      const names = Core.listInterrupted(running).map(({ name }) => name);
      expect(names).toEqual(["B", "Valve control", "A"]);
    });

    it("should list nothing for a Core that does not run", () => {
      const crashed = pretendSnapshot("crashed", { state: { activities: [writer] } });
      expect(Core.listInterrupted(crashed)).toEqual([]);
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

    it("should offer an update only with a newer release", () => {
      const latest = { snapshot: { latest: "0.64.0" } };
      expect(Core.canAsk("update", pretendSnapshot("running", latest))).toBe(true);
      expect(Core.canAsk("update", pretendSnapshot("held", latest))).toBe(false);
      expect(Core.canAsk("update", pretendSnapshot("running"))).toBe(false);
      expect(Core.canAsk("update_file", pretendSnapshot("running"))).toBe(true);
      expect(Core.canAsk("update_file", pretendSnapshot("held"))).toBe(false);
    });

    it("should not offer a version that the Core refuses, only a newer one", () => {
      const offers = (question: Core.Question, latest: string): boolean =>
        Core.canAsk(
          question,
          pretendSnapshot("running", { snapshot: { refused: "0.64.0", latest } }),
        );
      expect(offers("update", "0.64.0")).toBe(false);
      expect(offers("update", "0.64.1")).toBe(true);
      expect(offers("update_file", "0.64.0")).toBe(true);
    });

    it("should offer a version again that failed but is not refused", () => {
      const update = pretendUpdate({ phase: "failed" });
      const snapshot = { update, latest: "0.64.0" };
      expect(Core.canAsk("update", pretendSnapshot("running", { snapshot }))).toBe(
        true,
      );
    });

    it("should offer to install an update now only while it waits", () => {
      const update = pretendUpdate({ phase: "waiting" });
      const waiting = pretendSnapshot("running", { snapshot: { update } });
      expect(Core.canAsk("resume_update", waiting)).toBe(true);
      expect(Core.canAsk("resume_update", pretendSnapshot("running"))).toBe(false);
    });

    it("should offer to go back only when the Core can", () => {
      const goBack = PRETEND_GO_BACK;
      const can = pretendSnapshot("failed", { state: { goBack } });
      expect(Core.canAsk("go_back", can)).toBe(true);
      expect(Core.canAsk("go_back", pretendSnapshot("failed"))).toBe(false);
    });

    it.each<[Core.Condition, boolean]>([
      ["running", true],
      ["held", true],
      ["failed", true],
      ["starting", false],
      ["updating", false],
      ["unknown", false],
    ])("should ask to uninstall a Core that is %s: %s", (condition, asks) => {
      expect(Core.canAsk("uninstall", pretendSnapshot(condition))).toBe(asks);
    });

    it("should not ask to uninstall a Core while the tool gets its update", () => {
      const update = pretendUpdate({ phase: "running" });
      const updating = pretendSnapshot("running", { snapshot: { update } });
      expect(Core.canAsk("uninstall", updating)).toBe(false);
    });

    it("should ask to move the data only once the person chose a folder", () => {
      const folder = "/Volumes/Data/Synnax Core";
      expect(Core.canAsk("move", pretendSnapshot())).toBe(false);
      const chosen = pretendSnapshot("running", { snapshot: { folder } });
      expect(Core.canAsk("move", chosen)).toBe(true);
      const starting = pretendSnapshot("starting", { snapshot: { folder } });
      expect(Core.canAsk("move", starting)).toBe(false);
    });

    it("should ask only to stop a Core while its data moves", () => {
      const moving = pretendSnapshot("running", {
        state: { goBack: PRETEND_GO_BACK },
        snapshot: { latest: "0.64.0", folder: "/Volumes/Data", move: pretendMove() },
      });
      const asked = Core.questionZ.options.filter((q) => Core.canAsk(q, moving));
      expect(asked).toEqual(["stop"]);
    });
  });
});
