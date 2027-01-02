// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Size } from "@synnaxlabs/x";
import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { Core } from "@/core";
import {
  PRETEND_ENCRYPTED,
  PRETEND_SETTINGS,
  PRETEND_SHARED,
  pretendMove,
  type PretendOptions,
  pretendSnapshot,
} from "@/native/testutil";
import { renderWindow } from "@/window/testutil";

const button = (name: string | RegExp): HTMLElement =>
  screen.getByRole("button", { name });

const isDisabled = (name: string | RegExp): boolean =>
  button(name).getAttribute("aria-disabled") === "true";

const check = (name: string): HTMLInputElement => screen.getByLabelText(name);

const type = (name: string, value: string): void => {
  const field = screen.getByRole("textbox", { name });
  fireEvent.change(field, { target: { value } });
  fireEvent.blur(field);
};

const idle = (
  { state, ...rest }: PretendOptions = {},
  condition: Core.Condition = "running",
): Core.Snapshot =>
  pretendSnapshot(condition, { ...rest, state: { activities: [], ...state } });

const openSettings = (...args: Parameters<typeof renderWindow>) => {
  const window = renderWindow(...args);
  fireEvent.click(button("Settings"));
  return window;
};

describe("Settings", () => {
  it("should show the settings of the Core, and nothing to save", async () => {
    openSettings(idle({ state: { consoleUpdates: true } }));
    expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
      "value",
      "9090",
    );
    expect(screen.getByRole("textbox", { name: "Free space to keep" })).toHaveProperty(
      "value",
      "1",
    );
    expect(screen.getByText("All networks")).toBeTruthy();
    expect(check("Built-in Driver").checked).toBe(true);
    expect(check("Updates from the Console").checked).toBe(true);
    expect(check("Detailed log").checked).toBe(false);
    expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
    fireEvent.click(button("Back"));
    expect(screen.getByText("Synnax Core 0.63.0")).toBeTruthy();
  });

  describe("save", () => {
    it("should send only what changed, in one request", () => {
      const { change } = openSettings(idle());
      type("Port", "9200");
      fireEvent.click(check("Detailed log"));
      fireEvent.click(check("Built-in Driver"));
      fireEvent.click(check("Built-in Driver"));
      expect(screen.getByText("Not saved yet")).toBeTruthy();
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        port: 9200,
        verbose: true,
      });
    });

    it("should have nothing to save once each value is back", () => {
      openSettings(idle());
      type("Port", "9200");
      type("Port", "9090");
      expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
    });

    it("should put the values back on Discard", () => {
      const { change } = openSettings(idle());
      fireEvent.click(check("Detailed log"));
      fireEvent.click(button("Discard"));
      expect(check("Detailed log").checked).toBe(false);
      expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
      expect(change).not.toHaveBeenCalled();
    });

    it("should let the Console update the Core with no restart and no question", () => {
      const { change } = openSettings(pretendSnapshot());
      fireEvent.click(check("Updates from the Console"));
      expect(screen.getByText("Not saved yet")).toBeTruthy();
      fireEvent.click(button(/^Save$/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        consoleUpdates: true,
      });
    });

    it("should ask before it interrupts recordings, and keep the values", () => {
      const { change } = openSettings(pretendSnapshot());
      fireEvent.click(check("Detailed log"));
      expect(screen.getByText("Interrupts 3 recordings")).toBeTruthy();
      fireEvent.click(button(/^Save and restart/));
      expect(change).not.toHaveBeenCalled();
      const question = within(
        screen.getByRole("alertdialog", {
          name: "Interrupt 3 recordings to change the settings?",
        }),
      );
      expect(question.getByText("Load cells")).toBeTruthy();
      expect(question.getByText(/one task stays stopped/)).toBeTruthy();
      fireEvent.click(question.getByRole("button", { name: "Cancel" }));
      expect(check("Detailed log").checked).toBe(true);
      fireEvent.click(button(/^Save and restart/));
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", verbose: true });
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it("should drop the question when the recordings end, and not bring it back", () => {
      const { setCore } = openSettings(pretendSnapshot());
      fireEvent.click(check("Detailed log"));
      fireEvent.click(button(/^Save and restart/));
      setCore(idle());
      expect(screen.queryByRole("alertdialog")).toBeNull();
      setCore(pretendSnapshot());
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(check("Detailed log").checked).toBe(true);
    });

    it.each<Core.Condition>(["held", "stopped", "crashed", "failed"])(
      "should start a Core that is %s with the new settings",
      (condition) => {
        const { change } = openSettings(pretendSnapshot(condition));
        fireEvent.click(check("Detailed log"));
        fireEvent.click(button(/^Save and start/));
        expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", verbose: true });
      },
    );

    it("should not start a stopped Core for a setting that needs no restart", () => {
      const { change } = openSettings(pretendSnapshot("held"));
      fireEvent.click(check("Updates from the Console"));
      fireEvent.click(button(/^Save$/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        consoleUpdates: true,
      });
    });

    it("should keep the page while the Core restarts, until it has the values", () => {
      const { setCore } = openSettings(idle());
      type("Port", "9200");
      const request = { change: { type: "set", port: 9200 } } as const;
      setCore(idle({ snapshot: { request } }));
      expect(screen.getByText("Saving")).toBeTruthy();
      expect(isDisabled("Discard")).toBe(true);
      // The new process did not write yet.
      setCore({ ...idle({ snapshot: { request } }, "starting"), state: undefined });
      expect(screen.getByText("Starting")).toBeTruthy();
      expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
        "value",
        "9200",
      );
      const listener = { port: 9200, networks: "all", encrypted: false };
      setCore(idle({ state: { settings: { ...PRETEND_SETTINGS, listener } } }));
      expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
        "value",
        "9200",
      );
      expect(screen.queryByRole("button", { name: "Discard" })).toBeNull();
      // Someone changes the port again with the command.
      const other = { ...listener, port: 9300 };
      setCore(idle({ state: { settings: { ...PRETEND_SETTINGS, listener: other } } }));
      expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
        "value",
        "9300",
      );
    });

    it("should say why the Core did not take the values, and keep them", () => {
      const { setCore } = openSettings(idle());
      type("Port", "9200");
      const request = {
        change: { type: "set", port: 9200 },
        error: "nginx uses the port",
      } as const;
      setCore(idle({ snapshot: { request } }));
      expect(screen.getByText("Failed to change the settings")).toBeTruthy();
      expect(screen.getByText("Nginx uses the port.")).toBeTruthy();
      expect(button(/^Save and restart/)).toBeTruthy();
    });

    it("should keep the values when the Core fails to start with them", () => {
      const { setCore } = openSettings(idle());
      type("Port", "9200");
      const request = { change: { type: "set", port: 9200 } } as const;
      const listener = { port: 9200, networks: "all", encrypted: false };
      const settings = { ...PRETEND_SETTINGS, listener };
      // The Core reports the values that it read before it starts with them.
      setCore(idle({ snapshot: { request }, state: { settings } }, "starting"));
      setCore(idle({ snapshot: { request: { ...request, error: "no license" } } }));
      expect(screen.getByText("No license.")).toBeTruthy();
      expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
        "value",
        "9200",
      );
      expect(button(/^Save and restart/)).toBeTruthy();
    });

    it("should keep the values when the panel asks something else first", () => {
      const { ask } = openSettings(idle());
      type("Port", "9200");
      ask("restart");
      expect(screen.getByRole("alertdialog")).toBeTruthy();
      fireEvent.click(button("Cancel"));
      expect(screen.getByRole("textbox", { name: "Port" })).toHaveProperty(
        "value",
        "9200",
      );
    });
  });

  describe("network", () => {
    it("should help with the port that another program holds", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button("Change port"));
      expect(document.activeElement).toBe(
        screen.getByRole("textbox", { name: "Port" }),
      );
      expect(screen.getByText("Another program uses port 9090.")).toBeTruthy();
      type("Port", "9091");
      expect(screen.queryByText(/^Another program/)).toBeNull();
      expect(
        screen.getByText("Every Console, script, and Driver must then use port 9091."),
      ).toBeTruthy();
      fireEvent.click(button(/^Save and start/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", port: 9091 });
    });

    it("should take no port above the last one", () => {
      const { change } = openSettings(idle());
      type("Port", "65536");
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", port: 65535 });
    });

    it("should refuse a port that browsers block", () => {
      const { change } = openSettings(idle());
      type("Port", "1");
      expect(screen.getByText(/^Web browsers block port 1,/)).toBeTruthy();
      expect(screen.queryByText(/must then use port/)).toBeNull();
      fireEvent.click(button(/^Save and restart/));
      expect(change).not.toHaveBeenCalled();
      type("Port", "9091");
      expect(screen.queryByText(/^Web browsers block/)).toBeNull();
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", port: 9091 });
    });

    it.each<[string, Partial<installation.State>, boolean]>([
      ["other computers without TLS", {}, true],
      ["other computers with TLS", PRETEND_SHARED, false],
      ["only this computer", PRETEND_ENCRYPTED, false],
    ])("should warn of plain text with %s: %o", (_, state, warns) => {
      openSettings(idle({ state }));
      expect(screen.queryByText(/^Without TLS, anyone/) != null).toBe(warns);
    });

    it("should leave several addresses and networks to the settings file", () => {
      const settings = { ...PRETEND_SETTINGS, listener: undefined };
      const { change } = openSettings(idle({ state: { settings } }));
      expect(screen.getByText(/^The settings file has several/)).toBeTruthy();
      expect(screen.queryByRole("textbox", { name: "Port" })).toBeNull();
      fireEvent.click(check("Detailed log"));
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set", verbose: true });
    });
  });

  describe("free space to keep", () => {
    it("should send it in megabytes", () => {
      const { change } = openSettings(idle());
      type("Free space to keep", "2.5");
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        diskReserve: 2500,
      });
    });

    it("should refuse more than the disk has free", () => {
      const { change } = openSettings(idle());
      type("Free space to keep", "212");
      expect(screen.getByText("The disk has only 212 GB free.")).toBeTruthy();
      fireEvent.click(button(/^Save and restart/));
      expect(change).not.toHaveBeenCalled();
    });

    it("should not refuse other changes while the disk is full", () => {
      const disk = {
        telemetry: Size.gigabytes(400),
        free: Size.megabytes(900),
        size: Size.gigabytes(500),
        reserve: Size.gigabytes(1),
      };
      const { change } = openSettings(idle({ state: { disk, diskFull: true } }));
      expect(screen.queryByText(/^The disk has only/)).toBeNull();
      fireEvent.click(check("Detailed log"));
      fireEvent.click(button(/^Save and restart/));
      expect(change).toHaveBeenCalledOnce();
    });

    it("should warn when the data can fill the disk", () => {
      openSettings(idle());
      type("Free space to keep", "0");
      expect(screen.getByText(/^The data can then fill the whole disk/)).toBeTruthy();
    });
  });

  describe("folder", () => {
    const DATA = "/Library/Application Support/synnax-core/data";

    it("should let the person choose a new one, apart from the other values", () => {
      const { chooseFolder, change } = openSettings(idle());
      expect(screen.getByText(DATA)).toBeTruthy();
      fireEvent.click(button("Move…"));
      expect(chooseFolder).toHaveBeenCalledOnce();
      expect(change).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
    });

    it("should show how far the move is, and keep a save until it ends", () => {
      const { setCore } = openSettings(idle());
      fireEvent.click(check("Detailed log"));
      expect(isDisabled("Save and restart")).toBe(false);
      setCore(idle({ snapshot: { move: pretendMove() } }));
      expect(screen.getByText(/^12 GB of 48 GB copied/)).toBeTruthy();
      expect(isDisabled("Move…")).toBe(true);
      expect(screen.getByText("Save once the data has moved.")).toBeTruthy();
      expect(isDisabled("Save and restart")).toBe(true);
      setCore(idle({ snapshot: { move: pretendMove({ phase: "done" }) } }));
      expect(isDisabled("Save and restart")).toBe(false);
      expect(check("Detailed log").checked).toBe(true);
    });

    it("should say why the Core refused the folder, beside it", () => {
      const error = "the disk has only 2 GB free";
      const request = { change: { type: "move" }, error } as const;
      openSettings(idle({ snapshot: { request } }));
      expect(screen.getByText("Failed to move the data")).toBeTruthy();
      expect(screen.getByText("The disk has only 2 GB free.")).toBeTruthy();
      expect(isDisabled("Move…")).toBe(false);
    });

    it("should not show the failure of another change there", () => {
      const request = { change: { type: "stop" }, error: "raw" } as const;
      openSettings(idle({ snapshot: { request } }));
      expect(screen.queryByText("Failed to move the data")).toBeNull();
    });
  });

  it.each<[string, Partial<installation.State>, boolean]>([
    ["with TLS", PRETEND_ENCRYPTED, false],
    ["without TLS", {}, true],
  ])("should say %s if updates from the Console need TLS", (_, state, needs) => {
    openSettings(idle({ state: { ...state, consoleUpdates: true } }));
    expect(screen.queryByText("This needs TLS.") != null).toBe(needs);
  });

  describe("settings file", () => {
    it("should show it in Finder on macOS", () => {
      const { showSettings } = openSettings(idle(), "macos");
      fireEvent.click(button("Show settings file"));
      expect(showSettings).toHaveBeenCalledOnce();
      expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
    });

    it("should open it as an administrator on Windows", () => {
      const { showSettings } = openSettings(idle(), "windows");
      const open = button(/Open settings file$/);
      expect(within(open).getByLabelText("Needs an administrator")).toBeTruthy();
      fireEvent.click(open);
      expect(showSettings).toHaveBeenCalledOnce();
    });

    it("should show the error of a file that the Core cannot read", () => {
      const cause = { type: "config_invalid", message: "bad port: 909O" } as const;
      openSettings(
        pretendSnapshot("failed", { state: { settings: undefined, cause } }),
      );
      expect(screen.getByText(/must correct the settings file/)).toBeTruthy();
      expect(screen.getByText("bad port: 909O")).toBeTruthy();
      expect(screen.queryByLabelText("Detailed log")).toBeNull();
    });

    it("should name it when the Core reported no settings", () => {
      openSettings({ ...pretendSnapshot("unknown"), state: undefined });
      expect(screen.getByText(/^The Core did not report its settings/)).toBeTruthy();
      expect(button("Show settings file")).toBeTruthy();
    });
  });
});
