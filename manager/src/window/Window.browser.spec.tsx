// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_ENCRYPTED,
  PRETEND_FUTURE,
  PRETEND_GO_BACK,
  PRETEND_SHARED,
  pretendMove,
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
  it("should keep the name of the Core at the same place in each state", async () => {
    const measure = async (condition: Core.Condition): Promise<number> => {
      const { getByRole, unmount } = await renderWindow(
        pretendSnapshot(condition, { state: { activities: [] } }),
      );
      const name = getByRole("heading", { name: "Synnax Core 0.63.0" }).element();
      const { top } = name.getBoundingClientRect();
      await unmount();
      return top;
    };
    const top = await measure("running");
    for (const condition of ["starting", "held", "stopped", "crashed"] as const)
      expect(await measure(condition)).toBe(top);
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

  it("should draw the icon of the stop in red, but not its shield", async () => {
    const { getByRole } = await renderWindow(
      pretendSnapshot("running", { state: { activities: [] } }),
      { platform: "windows" },
    );
    const stop = getByRole("button", { name: /Stop/ }).element();
    const [shield, icon] = stop.querySelectorAll("svg");
    const { color } = getComputedStyle(stop);
    expect(getComputedStyle(shield).color).toBe(color);
    expect(getComputedStyle(icon).color).not.toBe(color);
  });

  const measureOverflow = (el: Element | null): number => {
    if (el == null) throw new Error("the window has no such part");
    return el.scrollHeight - el.clientHeight;
  };

  const getCards = (container: Element): Element | null =>
    container.querySelector(".manager-page__cards");

  it.each<[string, Partial<Core.Snapshot>]>([
    ["has a new version", { latest: "0.64.0" }],
    ["has the newest version", { check: "done" }],
    ["failed to check for updates", { check: "failed" }],
    ["waits to update", { update: pretendUpdate({ phase: "waiting" }) }],
  ])("should show a Core that %s in full, with no scroll", async (_, snapshot) => {
    const { container, getByRole } = await renderWindow(
      pretendSnapshot("running", { snapshot: { fileVault: true, ...snapshot } }),
    );
    expect(measureOverflow(getCards(container))).toBe(0);
    // The last recording that has room stands there whole.
    const list = getByRole("list", { name: "Recording now" }).element();
    const card = list.closest(".manager-page__card--scrolls");
    const first = list.firstElementChild?.getBoundingClientRect();
    expect(first?.bottom).toBeLessThan(card?.getBoundingClientRect().bottom ?? 0);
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
      expect(measureOverflow(getCards(container))).toBe(0);
      const list = getByRole("list", { name: "Recording now" }).element();
      const group = list.closest(".manager-page__card--scrolls");
      expect(measureOverflow(group)).toBeGreaterThan(0);
      // The first recording always stands there whole.
      const first = list.firstElementChild?.getBoundingClientRect();
      expect(first?.bottom).toBeLessThan(group?.getBoundingClientRect().bottom ?? 0);
    },
  );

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
      "should keep a full disk, %s, and the warnings in view",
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
        expect(measureOverflow(container.querySelector(".manager-window"))).toBe(0);
        if (snapshot.firewallOpen === false)
          expect(isInView(getByText(/^Windows Firewall/).element())).toBe(true);
        for (const el of [
          getByText("Data is not being saved"),
          getByText(/^The disk that holds/),
          getByRole("button", { name: /^Stop/ }),
          getByText(/^The date of this computer/),
          getByRole("button", { name: "More" }),
        ])
          expect(isInView(el.element())).toBe(true);
      },
    );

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
        const cards = getCards(container);
        if (cards == null) throw new Error("the window has no cards");
        expect(measureOverflow(cards)).toBeGreaterThan(0);
        // The cards fade out where more follow, and the last one ends above the fade.
        const { maskImage, paddingBottom } = getComputedStyle(cards);
        expect(maskImage).toContain(`${paddingBottom})`);
        const dismiss = getByRole("button", { name: "Dismiss" }).element();
        if (!(dismiss instanceof HTMLElement)) throw new Error("not an element");
        // On macOS, WebKit skips a button on Tab until a person changes a setting.
        dismiss.focus();
        expect(document.activeElement).toBe(dismiss);
        await userEvent.keyboard("{End}");
        await expect
          .poll(() => measureOverflow(cards) - cards.scrollTop)
          .toBeLessThan(1);
        for (const name of ["Stop", "More"])
          expect(isInView(getByRole("button", { name }).element())).toBe(true);
      },
    );
  });

  describe("menu", () => {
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

    it("should name the menu", async () => {
      const { getByRole } = await renderWindow(pretendSnapshot());
      await getByRole("button", { name: "More" }).click();
      await expect.element(getByRole("dialog", { name: "Core actions" })).toBeVisible();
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

  describe("items of the menu", () => {
    const SUPPORT = "Save support file";
    const UPDATE = ["Check for updates", "Update from a file…"];

    const openMenu = async (
      snapshot: Core.Snapshot,
      platform: Native.Bridge["platform"] = "macos",
    ): Promise<string[]> => {
      const { getByRole } = await renderWindow(snapshot, { platform });
      await getByRole("button", { name: "More" }).click();
      const items = getByRole("menuitem");
      await expect.element(items.first()).toBeVisible();
      return items.elements().map((el) => el.textContent.trim());
    };

    it.each<[Core.Condition, string[]]>([
      ["running", [SUPPORT, ...UPDATE, "Uninstall Core"]],
      ["stopped", [SUPPORT, ...UPDATE, "Uninstall Core"]],
      ["failed", [SUPPORT, ...UPDATE, "Uninstall Core"]],
      ["held", [SUPPORT, "Uninstall Core"]],
      ["starting", [SUPPORT]],
      ["updating", [SUPPORT]],
      ["unknown", [SUPPORT]],
    ])("should fit a Core that is %s", async (condition, names) => {
      expect(await openMenu(pretendSnapshot(condition))).toEqual(names);
    });

    it("should leave the uninstall to the settings of Windows", async () => {
      expect(await openMenu(pretendSnapshot(), "windows")).toEqual([
        SUPPORT,
        ...UPDATE,
      ]);
    });

    it.each<Core.Condition>(["running", "failed"])(
      "should let a Core that is %s go back to the version before",
      async (condition) => {
        const state = { goBack: PRETEND_GO_BACK };
        expect(await openMenu(pretendSnapshot(condition, { state }))).toContain(
          "Go back to 0.62.1",
        );
      },
    );

    it("should not go back while the tool gets an update", async () => {
      const state = { goBack: PRETEND_GO_BACK };
      const snapshot = { update: pretendUpdate({ step: "download" }) };
      expect(await openMenu(pretendSnapshot("running", { state, snapshot }))).toEqual([
        SUPPORT,
      ]);
    });

    it("should save a support file at once", async () => {
      const change = vi.fn();
      const { getByRole } = await renderWindow(pretendSnapshot("failed"), { change });
      await getByRole("button", { name: "More" }).click();
      await getByRole("menuitem", { name: SUPPORT }).click();
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "support_file" });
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

  describe("facts", () => {
    it.each([
      ["encrypts", PRETEND_ENCRYPTED],
      ["other computers reach", PRETEND_SHARED],
    ])("should show a Core that %s in full, with no scroll", async (_, state) => {
      const { container } = await renderWindow(pretendSnapshot("running", { state }));
      expect(measureOverflow(getCards(container))).toBe(0);
      const list = container.querySelector(".manager-page__card--scrolls");
      expect(measureOverflow(list)).toBe(0);
    });

    it("should show the button to copy a fact only on hover, and move nothing", async () => {
      const { getByRole, getByText } = await renderWindow(pretendSnapshot());
      const address = getByText("test-cell-2:9090");
      const { left } = address.element().getBoundingClientRect();
      const tools = getByRole("button", { name: "Copy address" })
        .element()
        .closest(".manager-reveal__tools");
      if (tools == null) throw new Error("the address has no tools");
      const opacity = (): string => getComputedStyle(tools).opacity;
      expect(opacity()).toBe("0");
      await address.hover();
      await expect.poll(opacity).toBe("1");
      expect(address.element().getBoundingClientRect().left).toBe(left);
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
      expect(measureOverflow(getCards(container))).toBe(0);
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
        getByRole("button", { name: "More" }),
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
      await userEvent.keyboard("a longer secret");
      await expect.element(field).toHaveAttribute("type", "password");
      await getByRole("button", { name: "Show password" }).click();
      await expect.element(field).toHaveAttribute("type", "text");
      await expect.element(field).toHaveValue("a longer secret");
      expect(change).not.toHaveBeenCalled();
      await field.click();
      await userEvent.keyboard("{Enter}");
      expect(change).toHaveBeenCalledExactlyOnceWith(
        { type: "setup" },
        "a longer secret",
      );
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
          request: { change: { type: "set", port: 9091 }, error: FOLDER_ERROR },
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

  it("should give the width of a long name to the time beside it", async () => {
    const name = "Combustion chamber thermocouples of the second stage, left side";
    const { getByText } = await renderWindow(
      pretendSnapshot("running", {
        state: { activities: [{ ...ACTIVITIES[0], name }] },
      }),
    );
    const label = getByText(name).element();
    expect(label.scrollWidth).toBeGreaterThan(label.clientWidth);
    const time = label.closest("li")?.lastElementChild;
    expect(time?.scrollWidth).toBeLessThanOrEqual(time?.clientWidth ?? 0);
    expect(time?.getBoundingClientRect().right).toBeLessThan(window.innerWidth);
  });

  it("should say on two lines that an update waits, beside its buttons", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", {
        snapshot: { update: pretendUpdate({ phase: "waiting" }) },
      }),
    );
    for (const text of ["0.64.0 installs later", "Waits for 3 recordings"]) {
      const el = getByText(text).element();
      const line = parseFloat(getComputedStyle(el).lineHeight);
      expect(el.getBoundingClientRect().height, text).toBeLessThan(2 * line);
    }
    for (const name of ["Cancel", "Update now"])
      expect(isInView(getByRole("button", { name }).element())).toBe(true);
  });

  it("should show how far a move is, with the buttons and the menu in view", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", {
        state: PRETEND_ENCRYPTED,
        snapshot: { move: pretendMove() },
      }),
    );
    for (const el of [
      getByRole("button", { name: /^Stop/ }),
      getByRole("button", { name: "Cancel" }),
      getByText(/^12 GB of 48 GB copied/),
      getByRole("button", { name: "More" }),
    ])
      expect(isInView(el.element())).toBe(true);
    const bar = getByRole("progressbar").element().getBoundingClientRect();
    const label = getByText(/^12 GB of 48 GB copied/)
      .element()
      .getBoundingClientRect();
    expect(label.top).toBeGreaterThanOrEqual(bar.bottom);
  });

  it.each([
    ["/Volumes/Data/Synnax Core"],
    ["D:\\Measurements of the engine test cell 2\\Winter campaign\\Synnax Core"],
    ["/Volumes/a_name_that_has_no_place_to_break_the_line_at_all_in_it/Synnax Core"],
  ])("should show the whole new folder %s in the question to move", async (folder) => {
    let ask: (question: Core.Question) => void = () => {};
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", { snapshot: { folder } }),
      {
        watchQuestion: (onAsk) => {
          ask = onAsk;
          return () => {};
        },
      },
    );
    ask("move");
    await expect.element(getByRole("alertdialog")).toBeVisible();
    const dialog = getByRole("alertdialog").element();
    expect(dialog.scrollWidth).toBeLessThanOrEqual(dialog.clientWidth);
    const { left, right } = getByText(folder).element().getBoundingClientRect();
    expect(left).toBeGreaterThanOrEqual(0);
    expect(right).toBeLessThanOrEqual(window.innerWidth);
    expect(isInView(getByRole("button", { name: /^Move/ }).element())).toBe(true);
  });

  it("should show the whole path of the data folder", async () => {
    const { getByText } = await renderWindow(pretendSnapshot());
    const path = getByText("/Library/Application Support/synnax-core/data").element();
    expect(path.scrollWidth).toBeLessThanOrEqual(path.clientWidth);
    expect(isInView(path)).toBe(true);
  });
});
