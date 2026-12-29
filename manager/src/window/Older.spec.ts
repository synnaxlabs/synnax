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
import { act, fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import type { Native } from "@/native";
import {
  PRETEND_DISK,
  PRETEND_ENCRYPTED,
  PRETEND_NEW,
  PRETEND_SHARED,
  pretendCopy,
  pretendOlder,
  pretendSnapshot,
} from "@/native/testutil";
import { renderWindow } from "@/window/testutil";

const USE = "Use this data";
const PATH = "/Users/ana/Desktop/synnax-data";
const STOPPED = pretendOlder({ path: "/Users/ana/synnax-data", running: false });
const NEW = pretendSnapshot("running", { state: PRETEND_NEW });
const BLOCKED = pretendSnapshot("failed", {
  state: {
    ...PRETEND_NEW,
    cause: { type: "port_in_use", message: "raw", port: 9090, program: "synnax" },
  },
});

const button = (name: string | RegExp): HTMLElement =>
  screen.getByRole("button", { name });

const click = async (el: HTMLElement): Promise<void> => {
  await act(async () => {
    fireEvent.click(el);
  });
};

const isDisabled = (name: string | RegExp): boolean =>
  button(name).getAttribute("aria-disabled") === "true";

const options = (): HTMLElement[] => screen.getAllByRole("option");

const selected = (): string[] =>
  options()
    .filter((el) => el.getAttribute("aria-selected") === "true")
    .map((el) => el.textContent);

const renderOlder = async (
  snapshot: Core.Snapshot,
  found: installation.OlderData[] = [],
  overrides: Partial<Native.Bridge> = {},
) => {
  const findData = vi.fn(async () => await Promise.resolve(found));
  const rendered = renderWindow(snapshot, undefined, { findData, ...overrides });
  await act(async () => {});
  return { ...rendered, findData };
};

describe("Older", () => {
  describe("during the first setup", () => {
    it("should show what it finds, with the first one selected", async () => {
      await renderOlder(NEW, [pretendOlder(), STOPPED]);
      expect(screen.getByText("We found the data of an older Core")).toBeTruthy();
      const [first, second] = options();
      expect(within(first).getByText("~/Desktop/synnax-data")).toBeTruthy();
      expect(within(first).getByText("48 GB, last used today")).toBeTruthy();
      expect(within(first).getByText("Running now")).toBeTruthy();
      expect(within(second).queryByText("Running now")).toBeNull();
      expect(selected()).toHaveLength(1);
      expect(selected()[0]).toContain("~/Desktop/synnax-data");
      expect(screen.queryByLabelText("New password")).toBeNull();
    });

    it("should say that it looks, and ask for no password yet", async () => {
      await renderOlder(NEW, [], { findData: async () => await new Promise(() => {}) });
      expect(screen.getByText("Looking for the data of an older Core")).toBeTruthy();
      expect(screen.queryByRole("button")).toBeNull();
    });

    it("should go on with the setup when it finds nothing", async () => {
      await renderOlder(NEW);
      expect(screen.getByLabelText("New password")).toBeTruthy();
    });

    it("should go on with the setup when the search fails", async () => {
      const error = vi.spyOn(console, "error").mockImplementation(() => {});
      const findData = async (): Promise<never> =>
        await Promise.reject(new Error("raw"));
      await renderOlder(NEW, [], { findData });
      expect(screen.getByLabelText("New password")).toBeTruthy();
      expect(error).toHaveBeenCalled();
    });

    it("should go on with the setup to start empty, and not ask again", async () => {
      const { setCore } = await renderOlder(NEW, [pretendOlder()]);
      await click(button("Start empty"));
      expect(screen.getByLabelText("New password")).toBeTruthy();
      setCore(pretendSnapshot("starting", { state: PRETEND_NEW }));
      setCore(NEW);
      expect(screen.getByLabelText("New password")).toBeTruthy();
    });

    it("should use the data of a Core that does not run with no question", async () => {
      const { change } = await renderOlder(NEW, [STOPPED]);
      await click(button(USE));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "use_data",
        path: STOPPED.path,
        stop: false,
      });
    });

    it("should ask before it stops an older Core that runs", async () => {
      const { change } = await renderOlder(NEW, [pretendOlder()]);
      await click(button(USE));
      expect(change).not.toHaveBeenCalled();
      const dialog = screen.getByRole("alertdialog", {
        name: "Stop the older Core and use its data?",
      });
      expect(document.activeElement).toBe(within(dialog).getByText("Cancel"));
      await click(button("Cancel"));
      expect(options()).toHaveLength(1);
      await click(button(USE));
      await click(button(USE));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "use_data",
        path: PATH,
        stop: true,
      });
    });

    it("should use the folder that the person selects", async () => {
      const { change } = await renderOlder(NEW, [pretendOlder(), STOPPED]);
      await click(options()[1]);
      await click(button(USE));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "use_data",
        path: STOPPED.path,
        stop: false,
      });
    });

    it("should show while the older Core holds the port, also in a restart", async () => {
      const { setCore, findData } = await renderOlder(BLOCKED, [
        pretendOlder(),
        STOPPED,
      ]);
      await click(options()[1]);
      setCore(pretendSnapshot("starting", { state: PRETEND_NEW }));
      expect(selected()[0]).toContain("~/synnax-data");
      setCore(BLOCKED);
      expect(selected()[0]).toContain("~/synnax-data");
      expect(findData).toHaveBeenCalledOnce();
      await click(button("Start empty"));
      expect(screen.getAllByText(/port 9090/i).length).toBeGreaterThan(0);
    });

    it("should leave the page when somebody else ends the setup", async () => {
      const { setCore } = await renderOlder(NEW, [pretendOlder()]);
      setCore(pretendSnapshot("running", { state: PRETEND_ENCRYPTED }));
      expect(screen.queryByText("We found the data of an older Core")).toBeNull();
      expect(button(/^Restart/)).toBeTruthy();
    });

    it("should look again when the person comes back, and keep the selection", async () => {
      const { findData } = await renderOlder(NEW, [pretendOlder(), STOPPED]);
      findData.mockResolvedValue([STOPPED, pretendOlder({ running: false })]);
      await act(async () => {
        window.dispatchEvent(new Event("focus"));
      });
      expect(screen.queryByText("Running now")).toBeNull();
      expect(selected()[0]).toContain("~/Desktop/synnax-data");
    });

    it("should stay when what it found is gone", async () => {
      const { findData } = await renderOlder(NEW, [STOPPED]);
      findData.mockResolvedValue([]);
      await act(async () => {
        window.dispatchEvent(new Event("focus"));
      });
      expect(screen.getByText("No data of an older Core found")).toBeTruthy();
      expect(button("Start empty")).toBeTruthy();
    });
  });

  describe("another folder", () => {
    const other = pretendOlder({ path: "/Volumes/Archive/data", running: false });

    it("should select the folder that the person chooses", async () => {
      const chooseData = async (): Promise<installation.OlderData> =>
        await Promise.resolve(other);
      const { change } = await renderOlder(NEW, [pretendOlder()], { chooseData });
      await click(button("Choose another folder…"));
      expect(options()).toHaveLength(2);
      expect(selected()[0]).toContain("/Volumes/Archive/data");
      await click(button(USE));
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "use_data",
        path: other.path,
        stop: false,
      });
    });

    it("should change nothing when the person chooses none", async () => {
      await renderOlder(NEW, [pretendOlder()]);
      await click(button("Choose another folder…"));
      expect(selected()[0]).toContain("~/Desktop/synnax-data");
    });

    it("should say why a folder does not work", async () => {
      // The native side rejects with text.
      const chooseData = vi.fn().mockRejectedValue("no data of a Core is in it");
      await renderOlder(NEW, [pretendOlder()], { chooseData });
      await click(button("Choose another folder…"));
      expect(screen.getByText("Can't use the folder")).toBeTruthy();
      expect(screen.getByText("No data of a Core is in it.")).toBeTruthy();
      expect(options()).toHaveLength(1);
    });
  });

  it("should offer another disk when a copy has no room", async () => {
    const disk = { ...PRETEND_DISK, free: Size.gigabytes(31) };
    const { chooseFolder, change } = await renderOlder(
      pretendSnapshot("running", { state: { ...PRETEND_NEW, disk } }),
      [pretendOlder()],
    );
    expect(screen.getByText("Not enough room for a copy")).toBeTruthy();
    expect(screen.getByText(/^It needs 49 GB.* has 31 GB free\.$/)).toBeTruthy();
    expect(isDisabled(USE)).toBe(true);
    await click(button(USE));
    expect(change).not.toHaveBeenCalled();
    await click(button("Use another disk…"));
    expect(chooseFolder).toHaveBeenCalledOnce();
  });

  it("should say when only this computer can connect afterwards", async () => {
    const note = /^Afterwards only this computer can connect/;
    await renderOlder(NEW, [
      pretendOlder(),
      pretendOlder({ path: STOPPED.path, listen: undefined }),
    ]);
    expect(screen.queryByText(note)).toBeNull();
    await click(options()[1]);
    expect(screen.getByText(note)).toBeTruthy();
  });

  it("should say why the Core did not use the data, and let the person retry", async () => {
    const request = {
      change: { type: "use_data", path: PATH, stop: true },
      error: "a Core of the user maria works with it",
    } as const;
    await renderOlder({ ...NEW, request }, [pretendOlder()]);
    expect(screen.getByText("Failed to use the older data")).toBeTruthy();
    expect(screen.getByText("A Core of the user maria works with it.")).toBeTruthy();
    expect(isDisabled(USE)).toBe(false);
  });

  it("should say why the Core did not move to another disk", async () => {
    const request = { change: { type: "move" }, error: "the disk is gone" } as const;
    await renderOlder({ ...NEW, request }, [pretendOlder()]);
    expect(screen.getByText("Failed to move the data")).toBeTruthy();
    expect(screen.getByText("The disk is gone.")).toBeTruthy();
  });

  describe("the copy", () => {
    const withCopy = (
      overrides: Partial<installation.Move>,
      state: Partial<installation.State> = PRETEND_NEW,
    ): Core.Snapshot =>
      pretendSnapshot("running", { state, snapshot: { move: pretendCopy(overrides) } });

    it("should show only the copy while a new Core waits for it", async () => {
      const { setCore, change } = await renderOlder(NEW, [pretendOlder()]);
      setCore(withCopy({}));
      expect(screen.getByText("Copying the data")).toBeTruthy();
      expect(screen.getByText(/^To .*synnax-core\/data 2$/)).toBeTruthy();
      expect(screen.getByText("Stay logged in until it is done.")).toBeTruthy();
      expect(screen.queryByLabelText("New password")).toBeNull();
      expect(screen.queryByText("Address")).toBeNull();
      await click(button("Cancel"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "cancel_move" });
    });

    it("should show the choice again after a copy that failed", async () => {
      const { setCore } = await renderOlder(NEW, [pretendOlder()]);
      setCore(withCopy({}));
      await act(async () => {
        setCore(withCopy({ phase: "failed", error: "the disk is full" }));
      });
      expect(screen.getByText("Failed to use the older data")).toBeTruthy();
      expect(screen.getByText(/^The disk is full\. The older folder is/)).toBeTruthy();
      expect(options()).toHaveLength(1);
    });

    it("should say what to do about the older Core after a cancel", async () => {
      const { setCore, dismissMove } = await renderOlder(NEW, [pretendOlder()]);
      setCore(withCopy({}));
      await act(async () => {
        setCore(withCopy({ phase: "failed" }));
      });
      expect(screen.getByText("The copy is canceled")).toBeTruthy();
      expect(
        screen.getByText(/To start the older Core again, stop this Core first\.$/),
      ).toBeTruthy();
      expect(screen.queryByText("Failed to use the older data")).toBeNull();
      expect(options()).toHaveLength(1);
      await click(button("Dismiss"));
      expect(dismissMove).toHaveBeenCalledOnce();
    });

    it("should say how it ended, and who can connect", async () => {
      const { setCore } = await renderOlder(
        withCopy({ phase: "done" }, PRETEND_ENCRYPTED),
      );
      expect(screen.getByText("The data is copied")).toBeTruthy();
      expect(screen.getByText(/^The older folder is still there\./)).toBeTruthy();
      // It would open the folder that this Core had before.
      expect(screen.queryByRole("button", { name: "Show" })).toBeNull();
      expect(screen.getByText("Only this computer can connect")).toBeTruthy();
      setCore(withCopy({ phase: "done" }, PRETEND_SHARED));
      expect(screen.getByText("The data is copied")).toBeTruthy();
      expect(screen.queryByText("Only this computer can connect")).toBeNull();
    });
  });

  describe("a password that each older Core started with", () => {
    const shared = pretendSnapshot("running", {
      state: { ...PRETEND_SHARED, setup: { username: "synnax", shared: true } },
      snapshot: { move: pretendCopy({ phase: "done" }) },
    });

    it("should let the person keep it", async () => {
      const { change, findData } = await renderOlder(shared);
      expect(findData).not.toHaveBeenCalled();
      // The result of the copy shows once the password is settled.
      expect(screen.queryByText("The data is copied")).toBeNull();
      await click(button("Keep the current password"));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "keep_password" });
    });

    it("should set a new one", async () => {
      const { change } = await renderOlder(shared);
      fireEvent.change(screen.getByLabelText("New password"), {
        target: { value: "a-long-password" },
      });
      await click(button("Set password"));
      expect(change).toHaveBeenCalledExactlyOnceWith(
        { type: "setup" },
        "a-long-password",
      );
    });
  });
});
