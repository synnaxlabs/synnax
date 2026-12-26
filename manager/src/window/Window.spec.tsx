// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_ENCRYPTED,
  PRETEND_GO_BACK,
  PRETEND_SHARED,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";
import { Window } from "@/window";

const renderWindow = (
  snapshot: Core.Snapshot,
  platform?: Native.Bridge["platform"],
) => {
  let setCore: (snapshot: Core.Snapshot) => void = () => {};
  let ask: (question: Core.Question) => void = () => {};
  const spies = {
    change: vi.fn(),
    check: vi.fn(),
    checkRelease: vi.fn(),
    chooseFile: vi.fn(),
    closeWindow: vi.fn(),
    dismissUpdate: vi.fn(),
    minimizeWindow: vi.fn(),
    openConsole: vi.fn(),
    saveCertificate: vi.fn(),
    showIcon: vi.fn(),
  };
  const bridge = pretend(snapshot, {
    ...spies,
    ...(platform != null && { platform }),
    watchCore: (onChange) => {
      setCore = onChange;
      onChange(snapshot);
      return () => {};
    },
    watchQuestion: (onAsk) => {
      ask = onAsk;
      return () => {};
    },
  });
  render(
    <Native.Provider bridge={bridge}>
      <Window />
    </Native.Provider>,
  );
  return {
    ...spies,
    setCore: (next: Core.Snapshot) => act(() => setCore(next)),
    ask: (question: Core.Question) => act(() => ask(question)),
  };
};

const button = (name: string | RegExp): HTMLElement =>
  screen.getByRole("button", { name });

// The buttons that copy a value have an icon and no words.
const buttonNames = (): string[] =>
  screen
    .queryAllByRole("button")
    .map(({ textContent }) => textContent.trim())
    .filter((name) => name.length > 0);

const MORE = "More";

describe("Window", () => {
  describe("state", () => {
    it.each<[Core.Condition, string[]]>([
      ["running", ["Restart", "Stop", "Open Console"]],
      ["starting", []],
      ["stopping", []],
      ["updating", []],
      ["held", ["Start Core"]],
      ["stopped", ["Start Core"]],
      ["crashed", ["Start Core"]],
      ["failed", ["Use another port", "Try again"]],
      ["unknown", ["Check again", "Open Console"]],
    ])("should offer what fits a Core that is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition));
      expect(buttonNames()).toEqual([...names, "Log", "Save support file"]);
    });

    it.each<[Core.Condition, boolean]>([
      ["running", true],
      ["starting", false],
      ["stopping", false],
      ["updating", false],
      ["held", false],
      ["stopped", true],
      ["crashed", true],
      ["failed", true],
      ["unknown", false],
    ])("should offer more ways to update when it is %s: %s", (condition, offers) => {
      renderWindow(pretendSnapshot(condition), "windows");
      expect(screen.queryByRole("button", { name: MORE }) != null).toBe(offers);
    });

    it("should show what records, the address, the version, and the data folder", () => {
      renderWindow(pretendSnapshot());
      expect(screen.getByText("test-cell-2, for 1d 3h")).toBeTruthy();
      expect(screen.getByText("Load cells")).toBeTruthy();
      expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
      expect(screen.getByText("0.63.0")).toBeTruthy();
      expect(
        screen.getByText("/Library/Application Support/synnax-core/data"),
      ).toBeTruthy();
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
      expect(screen.queryByText("Running")).toBeNull();
      expect(buttonNames().slice(0, 3)).toEqual(["Restart", "Stop", "Open Console"]);
      setCore(pretendSnapshot());
      expect(screen.getByText("Running")).toBeTruthy();
      expect(screen.queryByText(/^The disk that holds/)).toBeNull();
      expect(screen.queryByText("Not saved")).toBeNull();
    });

    it("should leave out a data folder that the Core does not know", () => {
      renderWindow(pretendSnapshot("running", { state: { data: "" } }));
      expect(screen.getByText("Version")).toBeTruthy();
      expect(screen.queryByText("Data")).toBeNull();
    });

    it.each<[Core.Condition, string[]]>([
      ["running", ["Restart", "Stop", "Allow updates from the Console"]],
      ["held", ["Start Core"]],
      ["stopped", []],
      ["failed", ["Use another port"]],
    ])("should mark what needs an administrator when it is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition));
      const locked = screen
        .queryAllByLabelText("Needs an administrator")
        .map((lock) =>
          lock.closest("button, .manager-window__line")?.textContent.trim(),
        );
      expect(locked).toEqual([...names, "Log", "Save support file"]);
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
      expect(screen.queryByText("Use another port")).toBeNull();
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

    it.each<[string, Core.Change]>([
      ["Log", { type: "log" }],
      ["Save support file", { type: "support_file" }],
    ])("should ask for a copy on %s", (name, copy) => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(new RegExp(`^${name}`)));
      expect(change).toHaveBeenCalledExactlyOnceWith(copy);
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
      fireEvent.click(button("Show icon"));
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

    it("should offer the next port, and use the one that the person types", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(/^Use another port/));
      const input = screen.getByRole("textbox");
      expect(document.activeElement).toBe(input);
      expect(button(/^Use port 9091/)).toBeTruthy();
      fireEvent.change(input, { target: { value: "9200" } });
      fireEvent.blur(input);
      fireEvent.click(button(/^Use port 9200/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set_port", port: 9200 });
    });

    it("should not offer the port that the other program holds", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(/^Use another port/));
      const input = screen.getByRole("textbox");
      fireEvent.change(input, { target: { value: "9090" } });
      fireEvent.blur(input);
      fireEvent.click(button(/^Use port 9090/));
      expect(change).not.toHaveBeenCalled();
    });
  });

  describe("connections", () => {
    const CODE = "XJ4B-NP4P-AHH6-UQKB";
    const setting = (name: string): HTMLInputElement => screen.getByLabelText(name);
    const ENCRYPT = "Encrypt connections";
    const OTHERS = "Let other computers connect";
    const UPDATES = "Allow updates from the Console";

    it.each<[string, Core.Snapshot, boolean, boolean]>([
      ["an older install", pretendSnapshot(), false, true],
      [
        "a new install",
        pretendSnapshot("running", { state: PRETEND_ENCRYPTED }),
        true,
        false,
      ],
    ])("should show the settings of %s", (_, snapshot, encrypts, others) => {
      renderWindow(snapshot);
      expect(setting(ENCRYPT).checked).toBe(encrypts);
      expect(setting(OTHERS).checked).toBe(others);
    });

    it.each<[string, string, string, Core.Change]>([
      [
        ENCRYPT,
        "Stop encrypting connections?",
        "Stop encrypting",
        { type: "set_encryption", on: false },
      ],
      [
        OTHERS,
        "Let other computers connect?",
        "Let them connect",
        { type: "set_other_computers", on: true },
      ],
    ])("should change '%s' only after a question", (name, message, answer, change) => {
      const state = { ...PRETEND_ENCRYPTED, activities: [] };
      const { change: spy } = renderWindow(pretendSnapshot("running", { state }));
      fireEvent.click(setting(name));
      expect(screen.getByRole("alertdialog", { name: message })).toBeTruthy();
      expect(spy).not.toHaveBeenCalled();
      fireEvent.click(button(new RegExp(`^${answer}`)));
      expect(spy).toHaveBeenCalledExactlyOnceWith(change);
    });

    it("should change updates from the Console with no question", () => {
      const { change, setCore } = renderWindow(
        pretendSnapshot("running", { state: PRETEND_ENCRYPTED }),
      );
      expect(setting(UPDATES).checked).toBe(false);
      fireEvent.click(setting(UPDATES));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set_console_updates",
        on: true,
      });
      const state = { ...PRETEND_ENCRYPTED, consoleUpdates: true };
      setCore(pretendSnapshot("running", { state }));
      expect(setting(UPDATES).checked).toBe(true);
      expect(screen.queryByText(/only when connections are encrypted/)).toBeNull();
      fireEvent.click(setting(UPDATES));
      expect(change).toHaveBeenLastCalledWith({
        type: "set_console_updates",
        on: false,
      });
    });

    it("should say that updates from the Console need encryption", () => {
      renderWindow(pretendSnapshot("running", { state: { consoleUpdates: true } }));
      expect(screen.getByText(/only when connections are encrypted/)).toBeTruthy();
    });

    it("should let the Console update a Core with several addresses", () => {
      const { addresses = [] } = PRETEND_ENCRYPTED;
      const more = addresses.map((address) => ({ ...address, port: 9091 }));
      const state = { addresses: [...addresses, ...more] };
      renderWindow(pretendSnapshot("running", { state }));
      expect(screen.queryByLabelText(ENCRYPT)).toBeNull();
      expect(setting(UPDATES)).toBeTruthy();
    });

    it("should not show the settings of a Core that is stopped", () => {
      renderWindow(pretendSnapshot("stopped"));
      expect(screen.queryByLabelText(UPDATES)).toBeNull();
      expect(screen.queryByLabelText(ENCRYPT)).toBeNull();
    });

    it("should leave no empty group for a Core that gives no details", () => {
      renderWindow({ ...pretendSnapshot(), state: undefined });
      expect(screen.queryByLabelText(UPDATES)).toBeNull();
      expect(document.querySelector(".manager-window__group:empty")).toBeNull();
    });

    it("should keep the settings away from a Core that a person must set up", () => {
      const state = { setup: { username: "synnax" }, activities: [] };
      renderWindow(pretendSnapshot("running", { state }));
      expect(screen.queryByLabelText(ENCRYPT)).toBeNull();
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
      const withFirewall = (firewallOpen: boolean): Core.Snapshot =>
        pretendSnapshot("running", { snapshot: { firewallOpen } });
      const { change, setCore } = renderWindow(withFirewall(false), "windows");
      const warning = /^Windows Firewall may block other computers/;
      expect(screen.getByText(warning)).toBeTruthy();
      fireEvent.click(button(/^Add rule/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set_other_computers",
        on: true,
      });
      setCore(withFirewall(true));
      expect(screen.queryByText(warning)).toBeNull();
      expect(screen.queryByRole("button", { name: /^Add rule/ })).toBeNull();
    });
  });

  describe("first setup", () => {
    const left = pretendSnapshot("running", {
      state: { activities: [], setup: { username: "synnax" } },
    });

    it("should ask for a password, and offer nothing else to do first", () => {
      renderWindow(left);
      expect(buttonNames()).toEqual(["Finish setup", "Log", "Save support file"]);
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
      expect(screen.queryByText("Running")).toBeNull();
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
      expect(buttonNames().slice(0, 2)).toEqual(["Use another port", "Try again"]);
      expect(screen.queryByLabelText("New password")).toBeNull();
      setCore(left);
      expect(screen.getByLabelText("New password")).toBeTruthy();
    });

    it("should not send a password that the Core refuses for its length", () => {
      const { change } = renderWindow(left);
      expect(screen.getByText("Use 15 to 256 characters")).toBeTruthy();
      const field = screen.getByLabelText("New password");
      ["a".repeat(14), "a".repeat(257)].forEach((value) => {
        fireEvent.change(field, { target: { value } });
        fireEvent.click(button(/^Finish setup/));
      });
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
      expect(screen.queryByText("Version")).toBeNull();
    });

    it("should update at once when nothing records", () => {
      const { change } = renderWindow(
        pretendSnapshot("running", { state: { activities: [] }, snapshot: latest }),
      );
      fireEvent.click(button("Update to 0.64.0"));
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
      fireEvent.click(button("Update to 0.64.0"));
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
      expect(screen.queryByText("Update to 0.64.0")).toBeNull();
      expect(screen.queryByRole("button", { name: MORE })).toBeNull();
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
        [["A"], "Waits for A"],
        [["A", "B"], "Waits for A and B"],
        [["A", "B", "C"], "Waits for A and 2 more"],
        [[], "Nothing is recording, so it starts soon"],
      ])("should say what the update waits for with %o", (activities, text) => {
        renderWindow(waiting(activities));
        expect(screen.getByText("0.64.0 installs after recording")).toBeTruthy();
        expect(screen.getByText(text)).toBeTruthy();
      });

      it("should cancel the update", () => {
        const { change } = renderWindow(waiting());
        fireEvent.click(button(/^Cancel update/));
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
      expect(screen.getByText("Checking…")).toBeTruthy();
      check({ check: "done" });
      expect(screen.getByText("Up to date")).toBeTruthy();
      check({ check: "done", latest: "0.64.0" });
      expect(screen.queryByText("Up to date")).toBeNull();
      check({ check: "failed" });
      expect(screen.getByText(/^Can't reach docs\.synnaxlabs\.com/)).toBeTruthy();
    });

    it("should go back only after a question", () => {
      const goBack = PRETEND_GO_BACK;
      const { change } = renderWindow(
        pretendSnapshot("running", { state: { goBack } }),
      );
      fireEvent.click(button(/^Go back to 0\.62\.1/));
      expect(change).not.toHaveBeenCalled();
      expect(screen.getByText("Recording now")).toBeTruthy();
      fireEvent.click(button(/^Go back/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "go_back" });
    });

    it("should let a Core that cannot start go back", () => {
      const goBack = PRETEND_GO_BACK;
      renderWindow(pretendSnapshot("failed", { state: { goBack } }));
      expect(button(/^Go back to 0\.62\.1/)).toBeTruthy();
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
      expect(screen.getByText("The Driver does not load.")).toBeTruthy();
      expect(screen.getByText(/^The Core put the data back\./)).toBeTruthy();
      fireEvent.click(button(/^Allow 0\.64\.0 again/));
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

    it("should offer no update to it, and no older version instead", () => {
      renderWindow(refusing("0.64.0"));
      expect(screen.getAllByRole("button", { name: /^Allow/ })).toHaveLength(1);
      expect(screen.queryByRole("button", { name: /^Update to/ })).toBeNull();
      expect(screen.queryByRole("button", { name: /^Go back/ })).toBeNull();
    });

    it("should offer a newer version", () => {
      renderWindow(refusing("0.64.1"));
      expect(button(/^Update to 0\.64\.1/)).toBeTruthy();
      expect(button(/^Allow 0\.64\.0 again/)).toBeTruthy();
    });

    it("should still allow it again after the person dismissed the failure", () => {
      const { change } = renderWindow({ ...refusing("0.64.0"), update: undefined });
      expect(screen.queryByText("Failed to update to 0.64.0")).toBeNull();
      expect(screen.queryByRole("button", { name: /^Update to/ })).toBeNull();
      fireEvent.click(button(/^Allow 0\.64\.0 again/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "retry_update" });
    });

    it("should allow it again when the tool knows no release", () => {
      const { change } = renderWindow({ ...refusing(), update: undefined });
      fireEvent.click(button(/^Allow 0\.64\.0 again/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "retry_update" });
    });

    it("should offer only a newer version after the person dismissed the failure", () => {
      renderWindow({ ...refusing("0.64.1"), update: undefined });
      expect(button(/^Update to 0\.64\.1/)).toBeTruthy();
      expect(screen.queryByRole("button", { name: /^Allow/ })).toBeNull();
    });
  });

  describe("title bar", () => {
    it("should leave the window buttons to macOS", () => {
      renderWindow(pretendSnapshot(), "macos");
      expect(screen.queryByRole("group", { name: "Window controls" })).toBeNull();
    });

    it("should draw the window buttons on Windows, with no maximize", () => {
      const { closeWindow, minimizeWindow } = renderWindow(
        pretendSnapshot(),
        "windows",
      );
      expect(screen.queryByRole("button", { name: "Maximize" })).toBeNull();
      fireEvent.click(button("Minimize"));
      expect(minimizeWindow).toHaveBeenCalledOnce();
      fireEvent.click(button("Close"));
      expect(closeWindow).toHaveBeenCalledOnce();
    });
  });
});
