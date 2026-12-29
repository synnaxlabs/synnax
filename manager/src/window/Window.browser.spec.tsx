// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_ENCRYPTED,
  PRETEND_FUTURE,
  PRETEND_SHARED,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";
import { Window } from "@/window";

const renderWindow = async (
  snapshot: Core.Snapshot,
  overrides?: Partial<Native.Bridge>,
) => {
  // As in `window.rs`, where Windows draws the title bar outside of the page.
  await page.viewport(420, overrides?.platform === "windows" ? 626 : 668);
  return await renderThemed(
    <Native.Provider bridge={pretend(snapshot, overrides)}>
      <Window />
    </Native.Provider>,
  );
};

const isInView = (el: Element): boolean => {
  const { top, bottom } = el.getBoundingClientRect();
  return top >= 0 && bottom <= window.innerHeight;
};

// The longest error that the Core gives: what to do about a folder that is not safe.
const FOLDER_ERROR =
  "the account WORKSTATION-12\\operator owns C:\\ProgramData\\Synnax\\config.yaml, so " +
  "the files in C:\\ProgramData\\Synnax are not safe to use. In File Explorer, rename " +
  "that folder, then install again. The old folder keeps its files. Or, if you trust " +
  "all files in it, make administrators the owner: open its Properties, select " +
  "Security, then Advanced, change the owner to Administrators, select " +
  '"Replace owner on subcontainers and objects", and install again';

const UPDATE_ERROR =
  "the new Core did not start: failed to open the engine: too many open files";

const ACTIVITIES = Array.from({ length: 24 }, (_, i): installation.Activity => ({
  type: "task",
  name: `Task ${i}`,
  started: TimeStamp.now(),
  autoStart: true,
}));

describe("Window", () => {
  it("should keep the same space around the words in each state", async () => {
    const measure = async (condition: Core.Condition): Promise<number> => {
      const { getByRole, unmount } = await renderWindow(
        pretendSnapshot(condition, { state: { activities: [] } }),
      );
      const name = condition === "running" ? "Open Console" : "Start Core";
      const { top } = getByRole("button", { name }).element().getBoundingClientRect();
      await unmount();
      return top;
    };
    // Both states have one line of words above their buttons.
    expect(await measure("running")).toBe(await measure("stopped"));
  });

  it("should keep the buttons and the address in view with many recordings", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", { state: { activities: ACTIVITIES } }),
    );
    expect(isInView(getByRole("button", { name: /^Stop/ }).element())).toBe(true);
    expect(isInView(getByText("test-cell-2:9090").element())).toBe(true);
    const last = getByText("Task 23").element();
    expect(isInView(last)).toBe(false);
    last.scrollIntoView();
    expect(isInView(last)).toBe(true);
    expect(isInView(getByRole("button", { name: /^Stop/ }).element())).toBe(true);
  });

  const measureOverflow = (el: Element | null): number => {
    if (el == null) throw new Error("the window has no such part");
    return el.scrollHeight - el.clientHeight;
  };

  const getGroups = (container: Element): Element | null =>
    container.querySelector(".manager-window__groups");

  it.each<[string, Partial<Core.Snapshot>]>([
    ["has a new version", { latest: "0.64.0" }],
    ["has the newest version", { check: "done" }],
    ["failed to check for updates", { check: "failed" }],
    ["waits to update", { update: pretendUpdate({ phase: "waiting" }) }],
  ])("should show a Core that %s in full, with no scroll", async (_, snapshot) => {
    const { container, getByRole } = await renderWindow(
      pretendSnapshot("running", { snapshot: { fileVault: true, ...snapshot } }),
    );
    expect(measureOverflow(getGroups(container))).toBe(0);
    const list = getByRole("list", { name: "Recording now" }).element();
    expect(measureOverflow(list.parentElement)).toBe(0);
  });

  it.each([
    ["three recordings", undefined],
    ["many recordings", ACTIVITIES],
  ])(
    "should scroll only the list of %s when an update failed",
    async (_, activities) => {
      const { container, getByRole } = await renderWindow(
        pretendSnapshot("running", {
          state: activities && { activities },
          snapshot: {
            fileVault: true,
            update: pretendUpdate({ phase: "failed", error: UPDATE_ERROR }),
          },
        }),
      );
      expect(measureOverflow(getGroups(container))).toBe(0);
      const list = getByRole("list", { name: "Recording now" }).element();
      const group = list.parentElement;
      expect(measureOverflow(group)).toBeGreaterThan(0);
      // The first recording always stands there whole.
      const first = list.firstElementChild?.getBoundingClientRect();
      expect(first?.bottom).toBeLessThan(group?.getBoundingClientRect().bottom ?? 0);
    },
  );

  it("should show the shield beside a switch in the size and color of the text", async () => {
    const { getByRole } = await renderWindow(pretendSnapshot("running"), {
      platform: "windows",
    });
    const line = getByRole("checkbox", { name: "Allow updates from the Console" })
      .element()
      .closest(".manager-window__line");
    const shield = line?.querySelector("[aria-label='Needs an administrator']");
    const label = line?.querySelector(".manager-window__label");
    if (shield == null || label == null) throw new Error("the line has no shield");
    expect(getComputedStyle(shield).color).toBe(resolve("var(--pluto-gray-l10)"));
    const { width, height } = shield.getBoundingClientRect();
    expect(width).toBeCloseTo(height, 0);
    expect(height).toBeGreaterThanOrEqual(parseFloat(getComputedStyle(label).fontSize));
  });

  it("should take the room for a failed update from the space around the mark", async () => {
    const measureMark = async (snapshot: Partial<Core.Snapshot>): Promise<DOMRect> => {
      const { container, unmount } = await renderWindow(
        pretendSnapshot("running", { state: PRETEND_SHARED, snapshot }),
      );
      const rect = container
        .querySelector(".manager-window__mark")
        ?.getBoundingClientRect();
      await unmount();
      if (rect == null) throw new Error("the window has no mark");
      return rect;
    };
    const calm = await measureMark({});
    const crowded = await measureMark({
      update: pretendUpdate({ phase: "failed", error: UPDATE_ERROR }),
    });
    expect(crowded.top).toBeLessThan(calm.top);
    expect(crowded.height).toBe(calm.height);
  });

  describe("many problems at once", () => {
    const onWindows = { platform: "windows" } as const;
    const windowsState: Partial<installation.State> = {
      ...PRETEND_FUTURE,
      data: "C:\\ProgramData\\Synnax\\data",
    };
    const waiting = pretendUpdate({ phase: "waiting" });
    const failed = pretendUpdate({ phase: "failed", error: UPDATE_ERROR });

    it.each<[string, Partial<Core.Snapshot>, Partial<Native.Bridge>?]>([
      ["an update on Windows", { firewallOpen: false, latest: "0.64.0" }, onWindows],
      [
        "a waiting update on Windows",
        { firewallOpen: false, update: waiting },
        onWindows,
      ],
      [
        "a failed update on Windows",
        { firewallOpen: false, update: failed },
        onWindows,
      ],
      [
        "a waiting update on macOS",
        { fileVault: true, iconHidden: true, update: waiting },
      ],
    ])(
      "should show a full disk and %s, with no scroll",
      async (_, snapshot, bridge) => {
        const { container, getByRole, getByText } = await renderWindow(
          pretendSnapshot("running", {
            state: {
              ...(bridge == null ? PRETEND_FUTURE : windowsState),
              diskFull: true,
            },
            snapshot,
          }),
          bridge,
        );
        // Only the list of recordings scrolls.
        expect(measureOverflow(container.querySelector(".manager-window"))).toBe(0);
        expect(measureOverflow(getGroups(container))).toBe(0);
        for (const el of [
          getByText("Data is not being saved"),
          getByText(/^The disk that holds/),
          getByRole("button", { name: /^Stop/ }),
          getByText(/^The date of this computer/),
          getByRole("button", { name: /^Save support file/ }),
        ])
          expect(isInView(el.element())).toBe(true);
      },
    );

    const listLines = (el: Element): DOMRect[] => {
      const lines: DOMRect[] = [];
      const texts = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      while (texts.nextNode() != null) {
        const range = document.createRange();
        range.selectNodeContents(texts.currentNode);
        lines.push(...range.getClientRects());
      }
      return lines;
    };

    it.each<[string, Partial<installation.State>, Partial<Core.Snapshot>, boolean]>([
      ["macOS", { ...PRETEND_FUTURE, diskFull: true }, { fileVault: true }, false],
      ["Windows", windowsState, { firewallOpen: false }, true],
    ])(
      "should scroll with the keys when a failed update has no room on %s",
      async (_, state, snapshot, windows) => {
        const { container, getByRole } = await renderWindow(
          pretendSnapshot("running", {
            state,
            snapshot: { ...snapshot, update: failed },
          }),
          windows ? onWindows : undefined,
        );
        const groups = getGroups(container);
        if (groups == null) throw new Error("the window has no groups");
        expect(measureOverflow(groups)).toBeGreaterThan(0);
        // A line cut in half shows that more follow.
        const { bottom } = groups.getBoundingClientRect();
        const cut = listLines(groups).filter(
          (line) => line.top + 3 < bottom && line.bottom - 3 > bottom,
        );
        expect(cut).not.toHaveLength(0);
        const dismiss = getByRole("button", { name: "Dismiss" }).element();
        if (!(dismiss instanceof HTMLElement)) throw new Error("not an element");
        // On macOS, WebKit skips a button on Tab until a person changes a setting.
        dismiss.focus();
        expect(document.activeElement).toBe(dismiss);
        await userEvent.keyboard("{End}");
        await expect
          .poll(() => measureOverflow(groups) - groups.scrollTop)
          .toBeLessThan(1);
        for (const name of [/^Stop/, /^Save support file/])
          expect(isInView(getByRole("button", { name }).element())).toBe(true);
      },
    );
  });

  describe("menu of the version", () => {
    it.each([
      ["Check for updates", "checkRelease"],
      ["Update from a file…", "chooseFile"],
    ] as const)("should pick %s, then close", async (name, action) => {
      const act = vi.fn();
      const { getByRole } = await renderWindow(pretendSnapshot(), { [action]: act });
      await getByRole("button", { name: "More" }).click();
      const item = getByRole("menuitem", { name });
      expect(isInView(item.element())).toBe(true);
      await item.click();
      expect(act).toHaveBeenCalledOnce();
      await expect.element(item).not.toBeInTheDocument();
    });

    it("should not check for updates twice at the same time", async () => {
      const { getByRole } = await renderWindow(
        pretendSnapshot("running", { snapshot: { check: "checking" } }),
      );
      await getByRole("button", { name: "More" }).click();
      await expect
        .element(getByRole("menuitem", { name: "Check for updates" }))
        .toBeDisabled();
    });
  });

  it("should show all of what to do about a full disk, with the buttons in view", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", { state: { diskFull: true } }),
    );
    const text = getByText(/^The disk that holds/).element();
    expect(isInView(text)).toBe(true);
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth);
    expect(isInView(getByRole("button", { name: /^Restart/ }).element())).toBe(true);
    expect(isInView(getByText("Not saved").first().element())).toBe(true);
  });

  describe("uninstall", () => {
    const openMenu = async (
      condition: Core.Condition,
      platform: Native.Bridge["platform"],
    ): Promise<string[]> => {
      const { getByRole } = await renderWindow(pretendSnapshot(condition), {
        platform,
      });
      await getByRole("button", { name: "More" }).click();
      const items = getByRole("menuitem");
      await expect.element(items.first()).toBeVisible();
      return items.elements().map((el) => el.textContent.trim());
    };

    it("should be the last item of the menu", async () => {
      expect(await openMenu("running", "macos")).toEqual([
        "Check for updates",
        "Update from a file…",
        "Uninstall Core",
      ]);
    });

    it("should be all of the menu for a Core that cannot update", async () => {
      expect(await openMenu("held", "macos")).toEqual(["Uninstall Core"]);
    });

    it("should leave it to the settings of Windows", async () => {
      expect(await openMenu("running", "windows")).toEqual([
        "Check for updates",
        "Update from a file…",
      ]);
    });

    it("should ask before it uninstalls", async () => {
      const change = vi.fn();
      const { getByRole } = await renderWindow(pretendSnapshot("stopped"), { change });
      await getByRole("button", { name: "More" }).click();
      await getByRole("menuitem", { name: "Uninstall Core" }).click();
      await expect
        .element(getByRole("heading", { name: "Uninstall the Core?" }))
        .toBeInTheDocument();
      expect(change).not.toHaveBeenCalled();
    });
  });

  describe("connections", () => {
    it.each([
      ["encrypts", PRETEND_ENCRYPTED],
      ["other computers reach", PRETEND_SHARED],
    ])("should show a Core that %s in full, with no scroll", async (_, state) => {
      const { container } = await renderWindow(pretendSnapshot("running", { state }));
      expect(measureOverflow(getGroups(container))).toBe(0);
      const list = container.querySelector(".manager-window__group--scrolls");
      expect(measureOverflow(list)).toBe(0);
    });

    it("should end the button for the firewall where the switches end", async () => {
      const { container, getByRole } = await renderWindow(
        pretendSnapshot("running", {
          state: { ...PRETEND_SHARED, activities: [] },
          snapshot: { firewallOpen: false },
        }),
      );
      const add = getByRole("button", { name: /^Add rule/ }).element();
      const knob = container.querySelector(".lyra-input__switch-indicator");
      expect(add.getBoundingClientRect().right).toBeCloseTo(
        knob?.getBoundingClientRect().right ?? 0,
        0,
      );
    });

    it.each([
      ["Encrypt connections", PRETEND_SHARED],
      ["Encrypt connections", {}],
      ["Let other computers connect", PRETEND_SHARED],
      ["Let other computers connect", PRETEND_ENCRYPTED],
    ])("should keep the question of %s in view", async (name, state) => {
      const { container, getByRole } = await renderWindow(
        pretendSnapshot("running", { state }),
        { platform: "windows" },
      );
      await getByRole("checkbox", { name }).click();
      const cancel = getByRole("button", { name: "Cancel" });
      await expect.element(cancel).toBeInTheDocument();
      expect(isInView(cancel.element())).toBe(true);
      const body = container.querySelector(".manager-window") ?? container;
      expect(measureOverflow(body)).toBe(0);
    });
  });

  describe("first setup", () => {
    const setupLeft = { activities: [], setup: { username: "synnax" } };

    it.each([
      ["in full", false],
      ["in full under a full disk", true],
    ])("should show %s, with no scroll", async (_, diskFull) => {
      const { container, getByRole } = await renderWindow(
        pretendSnapshot("running", {
          state: { ...setupLeft, diskFull },
          snapshot: { fileVault: true },
        }),
      );
      const finish = getByRole("button", { name: /^Finish setup/ }).element();
      expect(isInView(finish)).toBe(true);
      expect(measureOverflow(getGroups(container))).toBe(0);
    });

    it("should keep the field, the button, and an error in view", async () => {
      const { getByRole, getByLabelText, getByText } = await renderWindow(
        pretendSnapshot("running", {
          state: setupLeft,
          snapshot: {
            fileVault: true,
            request: { change: { type: "setup" }, error: UPDATE_ERROR },
          },
        }),
      );
      const field = getByLabelText("New password").element();
      const finish = getByRole("button", { name: /^Finish setup/ }).element();
      const error = getByText(/^The new Core did not start/).element();
      for (const el of [field, finish, error]) expect(isInView(el)).toBe(true);
    });

    it("should keep a full disk, the field, the buttons, and an error in view", async () => {
      const { getByRole, getByLabelText, getByText } = await renderWindow(
        pretendSnapshot("running", {
          state: { ...setupLeft, diskFull: true },
          snapshot: {
            fileVault: true,
            request: { change: { type: "setup" }, error: UPDATE_ERROR },
          },
        }),
      );
      const text = getByText(/^The disk that holds/).element();
      expect(text.scrollHeight).toBeLessThanOrEqual(text.clientHeight);
      for (const el of [
        getByText("Data is not being saved"),
        getByText(/^The disk that holds/),
        getByLabelText(/^New password/),
        getByRole("button", { name: /^Finish setup/ }),
        getByText(/^The new Core did not start/),
        getByRole("button", { name: /^Save support file/ }),
      ])
        expect(isInView(el.element())).toBe(true);
    });

    it("should send the password with Enter, hidden until the person shows it", async () => {
      const change = vi.fn();
      const { getByRole, getByLabelText } = await renderWindow(
        pretendSnapshot("running", { state: setupLeft }),
        { change },
      );
      const field = getByLabelText("New password");
      await expect.element(field).toHaveFocus();
      // Enter in an empty field sends nothing.
      await userEvent.keyboard("{Enter}");
      expect(change).not.toHaveBeenCalled();
      await userEvent.keyboard("a secret");
      await expect.element(field).toHaveAttribute("type", "password");
      await getByRole("button", { name: "Show password" }).click();
      await expect.element(field).toHaveAttribute("type", "text");
      await expect.element(field).toHaveValue("a secret");
      expect(change).not.toHaveBeenCalled();
      await field.click();
      await userEvent.keyboard("{Enter}");
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "setup" }, "a secret");
    });
  });

  it("should reach every note when the window has no room for all of them", async () => {
    const { getByRole } = await renderWindow(
      pretendSnapshot("running", {
        snapshot: {
          request: { change: { type: "stop" }, error: FOLDER_ERROR },
          iconHidden: true,
          fileVault: true,
        },
      }),
    );
    const show = getByRole("button", { name: "Add to Menu Bar" }).element();
    show.scrollIntoView();
    expect(isInView(show)).toBe(true);
    expect(isInView(getByRole("button", { name: /^Stop/ }).element())).toBe(true);
  });

  it("should show all of a long error, with the buttons in view", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("failed", {
        snapshot: {
          request: { change: { type: "set_port", port: 9091 }, error: FOLDER_ERROR },
        },
      }),
    );
    const text = getByText(/^The account WORKSTATION-12/).element();
    expect(text.textContent).toMatch(/and install again\.$/);
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth);
    expect(text.scrollHeight).toBeLessThanOrEqual(text.clientHeight);
    expect(isInView(text)).toBe(true);
    expect(isInView(getByRole("button", { name: "Try again" }).element())).toBe(true);
    expect(isInView(getByRole("button", { name: /^Log/ }).element())).toBe(true);
  });

  it("should give the width of a long name to the button beside it", async () => {
    const name = "Combustion chamber thermocouples of the second stage, left side";
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", {
        state: { activities: [{ ...ACTIVITIES[0], name }] },
        snapshot: { update: pretendUpdate({ phase: "waiting" }) },
      }),
    );
    const label = getByText(/^Waits for Combustion/).element();
    expect(label.scrollWidth).toBeGreaterThan(label.clientWidth);
    const button = getByRole("button", { name: /^Update now/ }).element();
    expect(button.scrollWidth).toBeLessThanOrEqual(button.clientWidth);
    expect(button.getBoundingClientRect().right).toBeLessThan(window.innerWidth);
  });

  it("should show the whole path of the data folder", async () => {
    const { getByText } = await renderWindow(pretendSnapshot());
    const path = getByText("/Library/Application Support/synnax-core/data").element();
    expect(path.scrollWidth).toBeLessThanOrEqual(path.clientWidth);
  });
});
