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
  PRETEND_ENCRYPTED,
  PRETEND_GO_BACK,
  PRETEND_SHARED,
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

    describe("connections", () => {
      const askWith = (
        question: Core.Question,
        state: Partial<installation.State>,
        snapshot?: Partial<Core.Snapshot>,
      ): installation.Prompt =>
        Core.describeQuestion(
          question,
          pretendSnapshot("running", { state: { activities: [], ...state }, snapshot }),
        );

      it.each<[Core.Question, string, string]>([
        [
          "encryption_on",
          "Encrypt connections?",
          "Interrupt 1 recording to encrypt connections?",
        ],
        [
          "encryption_off",
          "Stop encrypting connections?",
          "Interrupt 1 recording to stop encrypting connections?",
        ],
        [
          "other_computers_on",
          "Let other computers connect?",
          "Interrupt 1 recording to let other computers connect?",
        ],
        [
          "other_computers_off",
          "Let only this computer connect?",
          "Interrupt 1 recording to let in only this computer?",
        ],
      ])(
        "should ask about %s, and count what it interrupts",
        (question, idle, busy) => {
          const asked = askWith(question, {});
          expect(asked.message).toBe(idle);
          expect(asked.detail).toMatch(/^The Core restarts\. /);
          const interrupted = ask(question, [task("A", false)]);
          expect(interrupted.message).toBe(busy);
          expect(interrupted.detail).toMatch(
            /^Recording stops when the Core restarts\. After that, one task stays stopped/,
          );
        },
      );

      it("should say what other computers need after the encryption", () => {
        expect(askWith("encryption_on", {}).detail).toBe(
          "The Core restarts. Consoles, scripts, and Drivers on other computers must then use TLS, and trust the certificate of this Core. On this computer, `localhost` works as before.",
        );
      });

      it("should say who can read what without the encryption", () => {
        expect(askWith("encryption_off", PRETEND_SHARED).detail).toContain(
          "anyone on the network can read the passwords and the data",
        );
        expect(askWith("encryption_off", PRETEND_ENCRYPTED).detail).toContain(
          "Only this computer can connect now.",
        );
      });

      it("should name the license that other computers need", () => {
        const { detail } = askWith("other_computers_on", PRETEND_ENCRYPTED);
        expect(detail).toBe(
          "The Core restarts. A Desktop license works only on this computer. Other computers need an Enterprise license.",
        );
      });

      it("should name the firewall on Windows, and a Core that does not encrypt", () => {
        const [address] = PRETEND_ENCRYPTED.addresses ?? [];
        const plain = { addresses: [{ ...address, secure: false }] };
        const { detail } = askWith("other_computers_on", plain, {
          firewallOpen: false,
        });
        expect(detail).toContain("Windows Firewall gets a rule for them.");
        expect(detail).toContain("Connections are not encrypted, so anyone");
      });
    });

    describe("go back", () => {
      const askGoBack = (goBack: Partial<installation.GoBack>): installation.Prompt =>
        Core.describeQuestion(
          "go_back",
          pretendSnapshot("running", {
            state: { goBack: { ...PRETEND_GO_BACK, ...goBack } },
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
        expect(askGoBack({ removesTool: true }).detail).toContain(
          "Version 0.62.1 does not have this tool, so the icon and this window go away.",
        );
      });
    });
  });

  describe("Core.listInterrupted", () => {
    it("should list the recordings of a Core that runs", () => {
      const running = pretendSnapshot("running", { state: { activities: [writer] } });
      expect(Core.listInterrupted("update", running)).toEqual([writer]);
      expect(Core.listInterrupted("port", running)).toEqual([]);
    });

    it("should list nothing for a Core that does not run", () => {
      const crashed = pretendSnapshot("crashed", { state: { activities: [writer] } });
      expect(Core.listInterrupted("update", crashed)).toEqual([]);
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

    it.each<[Core.Question, Partial<installation.State>, boolean]>([
      ["encryption_on", {}, true],
      ["encryption_off", {}, false],
      ["encryption_on", PRETEND_ENCRYPTED, false],
      ["encryption_off", PRETEND_ENCRYPTED, true],
      ["other_computers_on", PRETEND_ENCRYPTED, true],
      ["other_computers_off", PRETEND_ENCRYPTED, false],
      ["other_computers_on", PRETEND_SHARED, false],
      ["other_computers_off", PRETEND_SHARED, true],
    ])("should ask about %s only when that changes it", (question, state, asks) => {
      expect(Core.canAsk(question, pretendSnapshot("running", { state }))).toBe(asks);
      expect(Core.canAsk(question, pretendSnapshot("stopped", { state }))).toBe(false);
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
  });
});
