// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import {
  PRETEND_ENCRYPTED,
  PRETEND_GO_BACK,
  PRETEND_SHARED,
  pretendMove,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";
import { renderWindow } from "@/window/testutil";

const button = (name: string | RegExp): HTMLElement =>
  screen.getByRole("button", { name });

const isDisabled = (name: string | RegExp): boolean =>
  button(name).getAttribute("aria-disabled") === "true";

// The buttons with only an icon have no words.
const buttonNames = (): string[] =>
  screen
    .queryAllByRole("button")
    .map(({ textContent }) => textContent.trim())
    .filter((name) => name.length > 0);

const DATA = "/Library/Application Support/synnax-core/data";
const FOOT = ["Settings", "Log", "More"];

describe("Window", () => {
  describe("state", () => {
    it.each<[Core.Condition, string[]]>([
      ["running", ["Restart", "Stop", "Open Console"]],
      ["starting", []],
      ["stopping", []],
      ["updating", []],
      ["moving", []],
      ["held", ["Start Core"]],
      ["stopped", ["Start Core"]],
      ["crashed", ["Start Core"]],
      ["failed", ["Change port", "Try again"]],
      ["unknown", ["Check again", "Open Console"]],
    ])("should offer what fits a Core that is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition));
      const folder = ["updating", "moving"].includes(condition) ? [] : [DATA];
      expect(buttonNames()).toEqual([...names, ...folder, ...FOOT]);
    });

    it("should show what records, the address, the version, and the data", () => {
      const { showData } = renderWindow(pretendSnapshot());
      expect(screen.getByText("Synnax Core 0.63.0")).toBeTruthy();
      expect(screen.getByText("Running for 1d 3h")).toBeTruthy();
      expect(screen.getByText("Load cells")).toBeTruthy();
      expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
      expect(screen.getByText("48 GB of data")).toBeTruthy();
      expect(screen.getByText("212 GB free")).toBeTruthy();
      expect(screen.getByRole("meter").getAttribute("aria-valuenow")).toBe("58");
      fireEvent.click(button(DATA));
      expect(showData).toHaveBeenCalledOnce();
    });

    it("should show the data folder before the Core knows its size", () => {
      renderWindow(pretendSnapshot("running", { state: { disk: undefined } }));
      expect(button(DATA)).toBeTruthy();
      expect(screen.queryByRole("meter")).toBeNull();
    });

    it("should say that a full disk saves nothing until it has room", () => {
      const { setCore } = renderWindow(
        pretendSnapshot("running", { state: { diskFull: true } }),
      );
      expect(screen.getByText("Data is not being saved")).toBeTruthy();
      expect(screen.getByText(/^The disk that holds/).textContent).toContain(
        "The disk that holds /Library/Application Support/synnax-core/data is full.",
      );
      expect(screen.getAllByText("Not saved")).toHaveLength(3);
      expect(screen.queryByText(/^Running/)).toBeNull();
      expect(buttonNames().slice(0, 3)).toEqual(["Restart", "Stop", "Open Console"]);
      setCore(pretendSnapshot());
      expect(screen.getByText(/^Running/)).toBeTruthy();
      expect(screen.queryByText(/^The disk that holds/)).toBeNull();
      expect(screen.queryByText("Not saved")).toBeNull();
    });

    it("should leave out a data folder that the Core does not know", () => {
      renderWindow(pretendSnapshot("running", { state: { data: "" } }));
      expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
      expect(screen.queryByRole("meter")).toBeNull();
      expect(screen.queryByRole("button", { name: DATA })).toBeNull();
    });

    it.each<[Core.Condition, string[]]>([
      ["running", []],
      ["held", ["Start Core"]],
      ["stopped", []],
      ["failed", []],
    ])("should mark what opens UAC when it is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition), "windows");
      const marked = screen
        .queryAllByLabelText("Needs an administrator")
        .map((shield) => shield.closest("button")?.textContent.trim());
      expect(marked).toEqual(names);
    });

    it("should mark nothing on macOS", () => {
      renderWindow(pretendSnapshot("held"));
      expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
    });

    it("should show the start steps of a Core that cannot start", () => {
      renderWindow(pretendSnapshot("failed"));
      expect(screen.getByText("Port 9090")).toBeTruthy();
      expect(screen.getByText("Used by nginx")).toBeTruthy();
      expect(screen.getByText("Not reached")).toBeTruthy();
    });

    it("should show the text of an error that nothing else explains, in full", () => {
      const message = `failed to open ${"a very long path/".repeat(20)}`;
      renderWindow(
        pretendSnapshot("failed", { state: { cause: { type: "other", message } } }),
      );
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.queryByText("Change port")).toBeNull();
    });

    it("should say why the last change failed", () => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change: { type: "stop" }, error: "it hangs" } },
        }),
      );
      expect(screen.getByText("Failed to stop the Core")).toBeTruthy();
      expect(screen.getByText("It hangs.")).toBeTruthy();
    });

    it("should offer no second change while one waits", () => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change: { type: "stop" } } },
        }),
      );
      fireEvent.click(button(/^Restart/));
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it("should ask for a copy of the log", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button("Log"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "log" });
    });

    it.each<[Core.Change, string]>([
      [{ type: "log" }, "Failed to open the log"],
      [{ type: "support_file" }, "Failed to save the support file"],
    ])("should say why the tool has no copy (%#)", (change, message) => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change, error: "the disk is full" } },
        }),
      );
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.getByText("The disk is full.")).toBeTruthy();
    });

    it("should bring back an icon that the user hid", () => {
      const { showIcon } = renderWindow(
        pretendSnapshot("running", { snapshot: { iconHidden: true } }),
      );
      fireEvent.click(button("Add to Menu Bar"));
      expect(showIcon).toHaveBeenCalledOnce();
    });

    it("should say when FileVault holds the start after a power loss", () => {
      const { setCore } = renderWindow(pretendSnapshot());
      expect(screen.queryByText(/FileVault/)).toBeNull();
      setCore(pretendSnapshot("running", { snapshot: { fileVault: true } }));
      expect(screen.getByText(/FileVault is on/)).toBeTruthy();
    });
  });

  describe("questions", () => {
    it.each<[string, Core.Change["type"], string]>([
      ["Stop", "stop", "Stop 3 recordings and the Core?"],
      ["Restart", "restart", "Interrupt 3 recordings to restart the Core?"],
    ])("should ask before %s", (name, type, message) => {
      const { change } = renderWindow(pretendSnapshot());
      fireEvent.click(button(new RegExp(`^${name}`)));
      expect(change).not.toHaveBeenCalled();
      const question = within(screen.getByRole("alertdialog", { name: message }));
      expect(document.activeElement).toBe(
        question.getByRole("button", { name: "Cancel" }),
      );
      fireEvent.click(question.getByRole("button", { name: new RegExp(`^${name}`) }));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type });
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it.each<[string, Core.Change["type"]]>([
      ["Stop", "stop"],
      ["Restart", "restart"],
    ])("should %s at once while nothing records", (name, type) => {
      const { change } = renderWindow(
        pretendSnapshot("running", { state: { activities: [] } }),
      );
      fireEvent.click(button(new RegExp(`^${name}`)));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type });
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it("should name the tasks that stay stopped, and list them first", () => {
      renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      const items = screen.getAllByRole("listitem").map((el) => el.textContent);
      expect(items[0]).toBe("Load cellsStays stopped");
      expect(items.filter((text) => text.includes("Stays stopped"))).toHaveLength(1);
    });

    it("should not list what a full disk does not save as a recording", () => {
      renderWindow(pretendSnapshot("running", { state: { diskFull: true } }));
      fireEvent.click(button(/^Restart/));
      const question = within(screen.getByRole("alertdialog"));
      expect(question.getByText("Not being saved")).toBeTruthy();
      expect(question.queryByText("Recording now")).toBeNull();
      const items = question.getAllByRole("listitem").map((el) => el.textContent);
      expect(items[0]).toBe("Load cellsStays stopped");
      expect(items[1]).toBe("Tank pressuresNot saved");
    });

    it.each([
      ["Cancel", () => fireEvent.click(button("Cancel"))],
      ["Escape", () => fireEvent.keyDown(button("Cancel"), { key: "Escape" })],
    ])("should change nothing on %s", (_, leave) => {
      const { change } = renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      leave();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(change).not.toHaveBeenCalled();
    });

    it("should ask what the panel hands to it", () => {
      const { ask } = renderWindow(pretendSnapshot());
      ask("restart");
      expect(
        screen.getByRole("alertdialog", { name: /restart the Core/ }),
      ).toBeTruthy();
    });

    it("should drop a question that lost its reason, and not bring it back", () => {
      const { setCore } = renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      setCore(pretendSnapshot("crashed"));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByText("Stopped by itself")).toBeTruthy();
      setCore(pretendSnapshot());
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
  });

  describe("connections", () => {
    const CODE = "XJ4B-NP4P-AHH6-UQKB";

    it.each<[string, Core.Snapshot, string, string]>([
      ["without TLS", pretendSnapshot(), "Security", "None"],
      [
        "on this computer only",
        pretendSnapshot("running", { state: PRETEND_ENCRYPTED }),
        "Connections from",
        "This computer only",
      ],
    ])("should say who can connect to a Core %s", (_, snapshot, label, value) => {
      renderWindow(snapshot);
      expect(screen.getByText(label)).toBeTruthy();
      expect(screen.getByText(value)).toBeTruthy();
    });

    it("should show each address of the Core", () => {
      const { addresses = [] } = PRETEND_SHARED;
      const more = addresses.map((address) => ({ ...address, port: 9091 }));
      const state = { addresses: [...addresses, ...more] };
      renderWindow(pretendSnapshot("running", { state }));
      expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
      expect(screen.getByText("test-cell-2:9091")).toBeTruthy();
    });

    it("should show no address of a Core that is stopped", () => {
      renderWindow(pretendSnapshot("stopped", { state: PRETEND_SHARED }));
      expect(screen.queryByText("Address")).toBeNull();
      expect(screen.queryByText(CODE)).toBeNull();
    });

    it("should leave no empty card for a Core that gives no details", () => {
      renderWindow({ ...pretendSnapshot(), state: undefined });
      expect(screen.getByText("Synnax Core")).toBeTruthy();
      expect(document.querySelector(".manager-page__card")).toBeNull();
    });

    it("should show the code, and save the certificate, for other computers", () => {
      const { saveCertificate, setCore } = renderWindow(
        pretendSnapshot("running", { state: PRETEND_SHARED }),
      );
      expect(screen.getByText(CODE)).toBeTruthy();
      expect(screen.queryByText(/no other computer can connect/)).toBeNull();
      fireEvent.click(button("Save certificate"));
      expect(saveCertificate).toHaveBeenCalledOnce();
      setCore(pretendSnapshot("running", { state: PRETEND_ENCRYPTED }));
      expect(screen.queryByText(CODE)).toBeNull();
    });

    it("should warn about a clock that is behind until a person corrects it", () => {
      const right = TimeStamp.now();
      vi.useFakeTimers({ now: new Date(2010, 0, 1) });
      try {
        const starts = right.sub(TimeSpan.days(30));
        const expires = right.add(TimeSpan.days(365));
        const ca = { certificate: "", fingerprint: "ab".repeat(32), starts, expires };
        renderWindow(pretendSnapshot("running", { state: { ...PRETEND_SHARED, ca } }));
        const warning = /^The date of this computer, 2010-01-01, is before/;
        expect(screen.getByText(warning)).toBeTruthy();
        vi.setSystemTime(right.date());
        act(() => {
          vi.advanceTimersByTime(TimeSpan.MINUTE.milliseconds);
        });
        expect(screen.queryByText(warning)).toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });

    it("should offer the firewall rule without a question, and only when it is missing", () => {
      const withFirewall = (
        firewallOpen: boolean,
        state?: Partial<installation.State>,
      ): Core.Snapshot =>
        pretendSnapshot("running", { state, snapshot: { firewallOpen } });
      const { change, setCore } = renderWindow(withFirewall(false), "windows");
      const warning = /^Windows Firewall may block/;
      expect(screen.getByText(warning)).toBeTruthy();
      fireEvent.click(button(/Add rule$/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        networks: "all",
      });
      setCore(withFirewall(true));
      expect(screen.queryByText(warning)).toBeNull();
      setCore(withFirewall(false, PRETEND_ENCRYPTED));
      expect(screen.queryByText(warning)).toBeNull();
    });
  });

  describe("first setup", () => {
    const left = pretendSnapshot("running", {
      state: { activities: [], setup: { username: "synnax" } },
    });

    it("should ask for a password, and offer nothing else to do first", () => {
      renderWindow(left);
      expect(buttonNames()).toEqual(["Finish setup", DATA, ...FOOT]);
      expect(screen.getByText("synnax")).toBeTruthy();
      expect(screen.queryByText("Nothing recording")).toBeNull();
    });

    it("should warn of a full disk, and still ask for the password of the user", () => {
      const state = {
        activities: [],
        diskFull: true,
        setup: { username: "ana" },
      };
      const { setCore } = renderWindow(pretendSnapshot("running", { state }));
      expect(screen.getByText("Data is not being saved")).toBeTruthy();
      expect(screen.queryByText(/^Running/)).toBeNull();
      expect(screen.queryByText("Nothing recording")).toBeNull();
      const field = screen.getByLabelText("New password for the user ana");
      fireEvent.change(field, { target: { value: "secret" } });
      setCore(pretendSnapshot("running", { state: { ...state, diskFull: false } }));
      expect(screen.queryByText("Data is not being saved")).toBeNull();
      expect(screen.getByLabelText("New password")).toHaveProperty("value", "secret");
    });

    it("should first help with a port that another program holds", () => {
      const { setCore } = renderWindow(
        pretendSnapshot("failed", { state: { setup: { username: "synnax" } } }),
      );
      expect(screen.getAllByText(/port 9090/i).length).toBeGreaterThan(0);
      expect(buttonNames().slice(0, 2)).toEqual(["Change port", "Try again"]);
      expect(screen.queryByLabelText("New password")).toBeNull();
      setCore(left);
      expect(screen.getByLabelText("New password")).toBeTruthy();
    });

    it("should not send a password that the Core refuses for its length", () => {
      const { change } = renderWindow(left);
      expect(screen.getByText("Use 15 to 256 characters")).toBeTruthy();
      const field = screen.getByLabelText("New password");
      for (const value of ["a".repeat(14), "a".repeat(257)]) {
        fireEvent.change(field, { target: { value } });
        fireEvent.click(button(/^Finish setup/));
      }
      expect(change).not.toHaveBeenCalled();
    });

    it("should send the password beside the change", () => {
      const { change } = renderWindow(left);
      fireEvent.click(button(/^Finish setup/));
      expect(change).not.toHaveBeenCalled();
      fireEvent.change(screen.getByLabelText("New password"), {
        target: { value: " a long secret " },
      });
      fireEvent.click(button(/^Finish setup/));
      expect(change).toHaveBeenCalledExactlyOnceWith(
        { type: "setup" },
        " a long secret ",
      );
    });

    it("should keep the password after a failure, and drop it once it is set", () => {
      const { setCore } = renderWindow(left);
      const field = (): HTMLElement | null => screen.queryByLabelText("New password");
      fireEvent.change(screen.getByLabelText("New password"), {
        target: { value: "a-long-password" },
      });
      const request = { change: { type: "setup" } } as const;
      setCore({ ...left, request });
      expect(field()).toHaveProperty("disabled", true);
      setCore({ ...left, request: { ...request, error: "raw" } });
      expect(screen.getByText("Failed to set the password")).toBeTruthy();
      expect(field()).toHaveProperty("value", "a-long-password");
      setCore(pretendSnapshot());
      expect(field()).toBeNull();
      setCore(left);
      expect(field()).toHaveProperty("value", "");
    });
  });

  describe("uninstall", () => {
    it.each<Core.Condition>(["running", "held", "stopped", "crashed", "failed"])(
      "should ask first, and say that the data stays, when it is %s",
      (condition) => {
        const { ask, change } = renderWindow(pretendSnapshot(condition));
        ask("uninstall");
        expect(
          screen.getByText(/data, settings, and logs stay on this Mac/),
        ).toBeTruthy();
        expect(change).not.toHaveBeenCalled();
        fireEvent.click(button(/^Uninstall/));
        expect(change).toHaveBeenCalledExactlyOnceWith({ type: "uninstall" });
      },
    );
  });

  describe("updates", () => {
    const latest = { latest: "0.64.0" };

    it("should show each step of an update, and no fact that is about to change", () => {
      renderWindow(pretendSnapshot("updating"));
      expect(screen.getByText("Updating to 0.64.0")).toBeTruthy();
      expect(screen.getByText("Install the new version")).toBeTruthy();
      expect(screen.queryByText("Address")).toBeNull();
      expect(screen.queryByRole("meter")).toBeNull();
    });

    it("should update at once when nothing records", () => {
      const { change } = renderWindow(
        pretendSnapshot("running", { state: { activities: [] }, snapshot: latest }),
      );
      expect(screen.getByText("Version 0.64.0 is available")).toBeTruthy();
      fireEvent.click(button("Update"));
      const question = within(
        screen.getByRole("alertdialog", { name: "Update from 0.63.0 to 0.64.0?" }),
      );
      expect(question.queryByText("After recording")).toBeNull();
      expect(change).not.toHaveBeenCalled();
      fireEvent.click(question.getByRole("button", { name: /^Update/ }));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "update",
        version: "0.64.0",
        whenIdle: false,
      });
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it.each([
      [/^Update now/, false],
      [/^After recording/, true],
    ])("should let the person choose %s while something records", (name, whenIdle) => {
      const { change } = renderWindow(pretendSnapshot("running", { snapshot: latest }));
      expect(screen.getByText("Version 0.64.0 is available")).toBeTruthy();
      fireEvent.click(button("Update"));
      expect(screen.getByText("Load cells")).toBeTruthy();
      expect(screen.getByText("Stays stopped")).toBeTruthy();
      fireEvent.click(button(name));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "update",
        version: "0.64.0",
        whenIdle,
      });
    });

    it("should let the native side ask about a file, and never see its path", () => {
      const { change, ask, setCore } = renderWindow(pretendSnapshot());
      setCore(pretendSnapshot("running", { snapshot: { file: "core.exe" } }));
      ask("update_file");
      expect(screen.getByText("core.exe")).toBeTruthy();
      fireEvent.click(button(/^After recording/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "update_file",
        whenIdle: true,
      });
    });

    it("should show the download of an update that then waits", () => {
      const download = pretendUpdate({ step: "download", whenIdle: true });
      const { setCore } = renderWindow(
        pretendSnapshot("running", { snapshot: { ...latest, update: download } }),
      );
      expect(screen.getByText("Getting 0.64.0")).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Update/ })).toBeNull();
      const update = { ...download, to: undefined };
      setCore(pretendSnapshot("running", { snapshot: { update } }));
      expect(screen.getByText("Checking the file")).toBeTruthy();
    });

    describe("that wait", () => {
      const update = pretendUpdate({ phase: "waiting", step: "download" });
      const waiting = (activities?: string[]): Core.Snapshot => {
        const snapshot = pretendSnapshot("running", { snapshot: { update } });
        if (activities == null || snapshot.state == null) return snapshot;
        const [first] = snapshot.state.activities;
        const named = activities.map((name) => ({ ...first, name }));
        return { ...snapshot, state: { ...snapshot.state, activities: named } };
      };

      it.each([
        [["A"], "Waits for 1 recording"],
        [["A", "B", "C"], "Waits for 3 recordings"],
        [[], "Starts soon"],
      ])("should say what the update waits for with %o", (activities, text) => {
        renderWindow(waiting(activities));
        expect(screen.getByText("0.64.0 installs later")).toBeTruthy();
        expect(screen.getByText(text)).toBeTruthy();
      });

      it("should cancel the update", () => {
        const { change } = renderWindow(waiting());
        fireEvent.click(button("Cancel"));
        expect(change).toHaveBeenCalledExactlyOnceWith({ type: "cancel_update" });
      });

      it("should ask before it interrupts the recordings", () => {
        const { change } = renderWindow(waiting());
        fireEvent.click(button(/^Update now/));
        expect(change).not.toHaveBeenCalled();
        expect(screen.getByText("Recording now")).toBeTruthy();
        fireEvent.click(button(/^Update now/));
        expect(change).toHaveBeenCalledExactlyOnceWith({ type: "resume_update" });
      });
    });

    it("should say what a check that the person asked for finds", () => {
      const { setCore } = renderWindow(pretendSnapshot());
      const check = (snapshot: Partial<Core.Snapshot>): void =>
        setCore({ ...pretendSnapshot(), ...snapshot });
      check({ check: "checking" });
      expect(screen.getByText("Checking for updates")).toBeTruthy();
      check({ check: "done" });
      expect(screen.getByText("This is the latest version")).toBeTruthy();
      check({ check: "done", latest: "0.64.0" });
      expect(screen.queryByText("This is the latest version")).toBeNull();
      check({ check: "failed" });
      expect(screen.getByText(/^Can't reach docs\.synnaxlabs\.com/)).toBeTruthy();
    });

    it("should go back only after a question", () => {
      const goBack = PRETEND_GO_BACK;
      const { change, ask } = renderWindow(
        pretendSnapshot("running", { state: { goBack } }),
      );
      ask("go_back");
      expect(change).not.toHaveBeenCalled();
      expect(screen.getByText("Recording now")).toBeTruthy();
      fireEvent.click(button(/^Go back/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "go_back" });
    });

    it("should say why the last update failed until the person dismisses it", () => {
      const update = pretendUpdate({ phase: "failed", error: "the disk is full" });
      const { dismissUpdate } = renderWindow(
        pretendSnapshot("running", { snapshot: { update } }),
      );
      expect(screen.getByText("Failed to update to 0.64.0")).toBeTruthy();
      expect(screen.getByText("The disk is full.")).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Allow/ })).toBeNull();
      fireEvent.click(button("Dismiss"));
      expect(dismissUpdate).toHaveBeenCalledOnce();
    });

    it("should allow a version again that the Core refuses", () => {
      const update = pretendUpdate({
        phase: "failed",
        refused: true,
        error: "the Driver does not load",
      });
      const { change, dismissUpdate } = renderWindow(
        pretendSnapshot("running", { snapshot: { update } }),
      );
      expect(
        screen.getByText(/^The Driver does not load\. The Core put the data back\./),
      ).toBeTruthy();
      fireEvent.click(button("Allow again"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "retry_update" });
      fireEvent.click(button("Dismiss"));
      expect(dismissUpdate).toHaveBeenCalledOnce();
    });
  });

  describe("a version that the Core refuses", () => {
    const refusing = (latest?: string): Core.Snapshot =>
      pretendSnapshot("running", {
        state: { goBack: PRETEND_GO_BACK },
        snapshot: {
          latest,
          refused: "0.64.0",
          update: pretendUpdate({ phase: "failed", refused: true, error: "raw" }),
        },
      });

    it("should offer no update to it", () => {
      renderWindow(refusing("0.64.0"));
      expect(screen.getAllByRole("button", { name: /^Allow/ })).toHaveLength(1);
      expect(screen.queryByRole("button", { name: /^Update/ })).toBeNull();
    });

    it("should offer a newer version", () => {
      renderWindow(refusing("0.64.1"));
      expect(screen.getByText("Version 0.64.1 is available")).toBeTruthy();
      expect(button("Allow again")).toBeTruthy();
    });

    it("should still allow it again after the person dismissed the failure", () => {
      const { change } = renderWindow({ ...refusing("0.64.0"), update: undefined });
      expect(screen.queryByText("Failed to update to 0.64.0")).toBeNull();
      expect(screen.getByText("Version 0.64.0 did not work here")).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Update/ })).toBeNull();
      fireEvent.click(button("Allow again"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "retry_update" });
    });

    it("should allow it again when the tool knows no release", () => {
      const { change } = renderWindow({ ...refusing(), update: undefined });
      fireEvent.click(button("Allow again"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "retry_update" });
    });

    it("should offer only a newer version after the person dismissed the failure", () => {
      renderWindow({ ...refusing("0.64.1"), update: undefined });
      expect(screen.getByText("Version 0.64.1 is available")).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Allow/ })).toBeNull();
    });
  });

  describe("a move of the data", () => {
    const folder = "/Volumes/Data/Synnax Core";

    it("should ask for the folder that the person chose, and never send its path", () => {
      const { change, ask } = renderWindow(
        pretendSnapshot("running", { snapshot: { folder } }),
      );
      ask("move");
      const question = within(
        screen.getByRole("alertdialog", {
          name: "Interrupt 3 recordings to move the data?",
        }),
      );
      expect(question.getByText(folder)).toBeTruthy();
      expect(change).not.toHaveBeenCalled();
      fireEvent.click(question.getByRole("button", { name: /^Move/ }));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "move" });
    });

    it("should show how far it is, and offer no change that must wait", () => {
      renderWindow(pretendSnapshot("running", { snapshot: { move: pretendMove() } }));
      expect(screen.getByText(`To ${folder}`)).toBeTruthy();
      expect(screen.getByText(/^12 GB of 48 GB copied/)).toBeTruthy();
      expect(screen.getByRole("progressbar").getAttribute("aria-valuenow")).toBe("25");
      expect(isDisabled("Restart")).toBe(true);
      expect(isDisabled(/^Stop/)).toBe(false);
      expect(screen.queryByRole("button", { name: DATA })).toBeNull();
    });

    it("should cancel it with one click, until the Core changes to the folder", () => {
      const { change, setCore } = renderWindow(
        pretendSnapshot("running", { snapshot: { move: pretendMove() } }),
      );
      fireEvent.click(button("Cancel"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "cancel_move" });
      const move = pretendMove({ phase: "switching" });
      setCore(pretendSnapshot("moving", { snapshot: { move } }));
      expect(screen.getByRole("progressbar")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    });

    it("should not add the firewall rule until it ends", () => {
      const move = pretendMove();
      const { setCore } = renderWindow(
        pretendSnapshot("running", { snapshot: { firewallOpen: false, move } }),
        "windows",
      );
      expect(isDisabled(/Add rule$/)).toBe(true);
      setCore(pretendSnapshot("running", { snapshot: { firewallOpen: false } }));
      expect(isDisabled(/Add rule$/)).toBe(false);
    });

    it("should show the old folder after it, until the person dismisses it", () => {
      const move = pretendMove({ phase: "done" });
      const { showOldData, dismissMove } = renderWindow(
        pretendSnapshot("running", { state: { data: folder }, snapshot: { move } }),
      );
      expect(screen.getByText("The data moved")).toBeTruthy();
      fireEvent.click(button("Show"));
      expect(showOldData).toHaveBeenCalledOnce();
      fireEvent.click(button("Dismiss"));
      expect(dismissMove).toHaveBeenCalledOnce();
    });

    it.each([
      ["the old folder", DATA, "Disk is gone. The Core uses the old folder."],
      // The Core can fail to start again after the change to the new folder.
      ["another folder", folder, "Disk is gone."],
    ])("should say why it failed when the Core uses %s", (_, data, detail) => {
      const move = pretendMove({ phase: "failed", error: "disk is gone" });
      const { dismissMove } = renderWindow(
        pretendSnapshot("running", { state: { data }, snapshot: { move } }),
      );
      expect(screen.getByText("Failed to move the data")).toBeTruthy();
      expect(screen.getByText(detail)).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Show" })).toBeNull();
      fireEvent.click(button("Dismiss"));
      expect(dismissMove).toHaveBeenCalledOnce();
    });

    it("should say which disk to connect when the folder is not there", () => {
      const cause = { type: "data_missing", message: "raw" } as const;
      renderWindow(pretendSnapshot("failed", { state: { cause } }));
      expect(screen.getByText(/^The folder with its data is not there\./)).toBeTruthy();
      expect(button("Try again")).toBeTruthy();
      expect(screen.queryByText(/raw/i)).toBeNull();
    });
  });

  describe("title bar", () => {
    it("should draw a title for the buttons of macOS", () => {
      renderWindow(pretendSnapshot(), "macos");
      expect(screen.getByText("Synnax Core Manager")).toBeTruthy();
    });

    it("should leave the title bar to Windows", () => {
      renderWindow(pretendSnapshot(), "windows");
      expect(screen.queryByText("Synnax Core Manager")).toBeNull();
      expect(screen.queryByRole("button", { name: "Close" })).toBeNull();
    });
  });
});
