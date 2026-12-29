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
import {
  PRETEND_NEW,
  pretendCopy,
  pretendMove,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";

const describeCause = (
  cause: installation.Cause | undefined,
  condition: Core.Condition = "failed",
): Core.Description => Core.describe(pretendSnapshot(condition, { state: { cause } }));

describe("Core.formatAddress", () => {
  const address = (host: string, loopback: boolean): installation.Address => ({
    host,
    port: 9090,
    secure: true,
    loopback,
    plainLoopback: true,
  });

  it.each([
    ["test-cell-2", "test-cell-2:9090"],
    ["10.0.0.4", "10.0.0.4:9090"],
    ["::1", "[::1]:9090"],
  ])("should join the host %s and its port", (host, want) => {
    expect(Core.formatAddress(address(host, false))).toBe(want);
  });

  it("should name the computer in place of a host that only its programs can use", () => {
    const shared = { ...address("localhost", false), networkHost: "test-cell-2" };
    expect(Core.formatAddress(shared)).toBe("test-cell-2:9090");
  });

  it("should not name the computer when only its own programs can connect", () => {
    expect(Core.formatAddress(address("test-cell-2", true))).toBe("localhost:9090");
  });
});

describe("Core.formatName", () => {
  it("should name the version of the Core", () => {
    const { state } = pretendSnapshot("running", { state: { version: "0.63.2" } });
    expect(Core.formatName(state)).toBe("Synnax Core 0.63.2");
  });

  it("should leave the version out before the Core wrote one", () => {
    expect(Core.formatName(undefined)).toBe("Synnax Core");
  });
});

describe("Core.describe", () => {
  it.each<[Core.Condition, string, string]>([
    ["running", "success", "Running"],
    ["starting", "loading", "Starting"],
    ["stopping", "loading", "Stopping"],
    ["updating", "loading", "Updating to 0.64.0"],
    ["moving", "loading", "Moving data"],
    ["held", "warning", "Stopped"],
    ["stopped", "warning", "Stopped"],
    ["crashed", "error", "Stopped by itself"],
    ["failed", "error", "Can't start"],
    ["unknown", "warning", "Can't tell"],
  ])("should show a Core that is %s as %s", (condition, variant, title) => {
    expect(Core.describe(pretendSnapshot(condition))).toMatchObject({ variant, title });
  });

  it("should say what to do about a full disk while the Core runs", () => {
    const state = { data: "/data", diskFull: true };
    const { variant, title, detail } = Core.describe(
      pretendSnapshot("running", { state }),
    );
    expect(variant).toBe("error");
    expect(title).toBe("Data is not being saved");
    expect(detail).toContain("The disk that holds `/data` is full.");
    expect(Core.describe(pretendSnapshot("crashed", { state })).title).toBe(
      "Stopped by itself",
    );
  });

  it("should say which step of the setup is left, and for which user", () => {
    const snapshot = pretendSnapshot("running", {
      state: { setup: { username: "ana", shared: false } },
    });
    expect(Core.describe(snapshot)).toMatchObject({
      variant: "success",
      title: "Running",
      reason: "One step left: finish the setup",
      detail:
        "One step left: choose a password for the user `ana`. Then the Console opens in your browser, where you log in and add your license.",
    });
  });

  it("should say why the password of older data has to change", () => {
    const state = { activities: [], setup: { username: "synnax", shared: true } };
    const { reason, detail } = Core.describe(pretendSnapshot("running", { state }));
    expect(reason).toBe("One step left: choose a password");
    expect(detail).toBe(
      "One step left: the user `synnax` still has the password that every older Core started with. Choose a new one, and use it in your scripts too.",
    );
  });

  it("should say that a new Core records nothing while it gets older data", () => {
    const describeCopy = (condition: Core.Condition): Core.Description =>
      Core.describe(
        pretendSnapshot(condition, {
          state: PRETEND_NEW,
          snapshot: { move: pretendCopy() },
        }),
      );
    for (const condition of ["running", "moving"] as const)
      expect(describeCopy(condition)).toEqual({
        variant: "loading",
        title: "Copying data",
        reason: "",
        detail: "Nothing records until the copy is done.",
      });
  });

  it("should first tell of a full disk when a step of the setup is left", () => {
    const state = { diskFull: true, setup: { username: "ana", shared: false } };
    expect(Core.describe(pretendSnapshot("running", { state }))).toMatchObject({
      variant: "error",
      title: "Data is not being saved",
    });
  });

  it("should say that a stopped Core starts at the end of a move of its data", () => {
    const describeStopped = (phase: installation.MovePhase): string =>
      Core.describe(
        pretendSnapshot("stopped", { snapshot: { move: pretendMove({ phase }) } }),
      ).detail;
    expect(describeStopped("copying")).toBe(
      "Nothing records until someone starts the Core or the copy of its data is done.",
    );
    expect(describeStopped("failed")).toBe(
      "Nothing records until someone starts the Core.",
    );
  });

  it("should never call a Core that does not answer stopped", () => {
    const { title, reason, detail } = Core.describe(pretendSnapshot("unknown"));
    expect(`${title} ${reason} ${detail}`).not.toMatch(/stopped/i);
    expect(detail).toContain("may still be recording");
  });

  it.each<[installation.Step, string]>([
    ["config", "Reading the settings"],
    ["data", "Opening the data"],
    ["services", "Loading channels and users"],
    ["port", "Opening its port"],
    ["driver", "Starting the Driver"],
    ["serve", "Serving clients"],
  ])("should name the step %s of a start", (step, reason) => {
    const snapshot = pretendSnapshot("starting", { state: { step } });
    expect(Core.describe(snapshot).reason).toBe(reason);
  });

  it("should say that a start takes a moment before the Core writes its state", () => {
    const snapshot = { ...pretendSnapshot("starting"), state: undefined };
    expect(Core.describe(snapshot).reason).toBe("This can take a moment");
  });

  it.each<[Partial<installation.Update>, string, string]>([
    [
      { step: "download" },
      "Updating to 0.64.0",
      "The Core still records until the next step. If a step fails, 0.63.0 comes back by itself.",
    ],
    [
      { step: "stop", to: undefined },
      "Updating",
      "Nothing records during the update. If a step fails, 0.63.0 comes back by itself.",
    ],
    [
      { step: "restore" },
      "Going back to 0.63.0",
      "The new version does not work. Nothing records until 0.63.0 starts.",
    ],
    [
      { step: "install", undo: true, to: "0.62.1" },
      "Going back to 0.62.1",
      "Nothing records until the earlier version starts.",
    ],
  ])("should say what the update %o means for a recording", (update, title, detail) => {
    const snapshot = { update: pretendUpdate(update) };
    const description = Core.describe(pretendSnapshot("updating", { snapshot }));
    expect(description).toMatchObject({ title, detail });
  });

  it("should show an update that it cannot read", () => {
    const snapshot = pretendSnapshot("updating", { snapshot: { update: undefined } });
    expect(Core.describe(snapshot)).toMatchObject({
      title: "Updating",
      reason: "This can take a moment",
    });
  });

  it("should name the administrator behind a hold, and when", () => {
    const created = TimeStamp.now();
    const time = created.toString("dateTime", "local");
    const { reason, detail } = Core.describe(
      pretendSnapshot("held", {
        snapshot: { hold: { user: "ana", created, startType: "automatic" } },
      }),
    );
    expect(reason).toBe(`By ana, ${time}`);
    expect(detail).toBe(
      `\`ana\` stopped it on purpose, ${time}. Ask before you start it.`,
    );
  });

  it("should name an administrator for a hold that it cannot read", () => {
    const { reason, detail } = Core.describe(
      pretendSnapshot("held", { snapshot: { hold: undefined } }),
    );
    expect(reason).toBe("By an administrator");
    expect(detail).toBe(
      "An administrator stopped it on purpose. Ask before you start it.",
    );
  });

  describe("causes", () => {
    it("should name the program that holds the port", () => {
      const { reason, detail, error } = describeCause({
        type: "port_in_use",
        message: "in use",
        port: 9090,
        program: "nginx.exe",
      });
      expect(reason).toBe("nginx.exe is using port 9090");
      expect(detail).toBe(
        "`nginx.exe` is using port 9090. Close it, then try again. If you need both, give the Core another port.",
      );
      expect(error).toBeUndefined();
    });

    it("should say that another program holds the port when none is known", () => {
      const cause = { type: "port_in_use", message: "in use", port: 9090 } as const;
      expect(describeCause(cause).reason).toBe("Another program is using port 9090");
      expect(describeCause(cause).detail).toMatch(
        /^Another program is using port 9090\./,
      );
    });

    it.each<[Exclude<installation.CauseType, "port_in_use" | "other">, string]>([
      ["disk_full", "The disk is full"],
      ["data_locked", "Another program is using its data"],
      ["data_missing", "Its data folder is not there"],
      ["data_refused", "This version can't open its data"],
      ["config_invalid", "A setting is wrong"],
      ["certificate_invalid", "Its certificate can't be used"],
      ["driver_unavailable", "The Driver can't load"],
    ])("should name the cause %s in one short line", (type, reason) => {
      expect(describeCause({ type, message: "raw" }).reason).toBe(reason);
    });

    it.each<Exclude<installation.CauseType, "port_in_use">>([
      "config_invalid",
      "certificate_invalid",
      "driver_unavailable",
      "other",
    ])("should carry the text of the error for the cause %s", (type) => {
      expect(describeCause({ type, message: "raw text" }).error).toBe("raw text");
    });

    it("should show what the Core says to do about data that it refuses", () => {
      const message = "Data was last opened by Core 0.64.0. Run Core 0.64.0 or newer.";
      const { detail, error } = describeCause({ type: "data_refused", message });
      expect(detail).toBe(message);
      expect(error).toBeUndefined();
      expect(describeCause({ type: "data_refused", message: "too new" }).detail).toBe(
        "Too new.",
      );
    });

    it("should start the line of an error that nothing else explains as a sentence", () => {
      const message = "failed to open the engine";
      const { reason, error } = describeCause({ type: "other", message });
      expect(reason).toBe("Failed to open the engine");
      expect(error).toBe(message);
    });

    it("should say when no cause is known", () => {
      expect(describeCause(undefined)).toMatchObject({
        reason: "No cause was found",
        detail: "Try again. If it fails again, tell your administrator.",
      });
    });

    it("should say since when a Core that stopped by itself records nothing", () => {
      const updated = TimeStamp.now();
      const since = `Nothing has recorded since ${updated.toString("dateTime", "local")}.`;
      const cause = { type: "disk_full", message: "no space left" } as const;
      const withCause = pretendSnapshot("crashed", { state: { updated, cause } });
      expect(Core.describe(withCause).detail).toBe(
        `${since} The disk is full. Free some space, then start the Core.`,
      );
      const without = pretendSnapshot("crashed", { state: { updated } });
      expect(Core.describe(without).detail).toBe(
        `${since} Start the Core again. If it stops again, tell your administrator.`,
      );
    });
  });
});
