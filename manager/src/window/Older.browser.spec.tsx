// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_DISK,
  PRETEND_ENCRYPTED,
  PRETEND_NEW,
  pretendCopy,
  pretendOlder,
  pretendSnapshot,
} from "@/native/testutil";
import { Window } from "@/window";

const NEW = pretendSnapshot("running", { state: PRETEND_NEW });
const IN_USE = pretendSnapshot("running");

const LONG = pretendOlder({
  path: "/Users/ana/Documents/Projects/2024/hot-fire-campaign/telemetry/test-stand-2/synnax-data",
  running: true,
});

// Nothing in a name lets a line end in it.
const ONE_WORD = pretendOlder({
  path: `/Users/ana/${"telemetry".repeat(12)}`,
  running: false,
});

const MANY = Array.from({ length: 12 }, (_, i) =>
  pretendOlder({
    path: `/Users/ana/stands/stand-${i}/synnax-data`,
    written: TimeStamp.now().sub(TimeSpan.days(i)),
    running: i === 0,
  }),
);

const renderWindow = async (
  snapshot: Core.Snapshot,
  found: installation.OlderData[],
  overrides: Partial<Native.Bridge> = {},
) => {
  await page.viewport(420, overrides.platform === "windows" ? 626 : 668);
  const bridge = pretend(snapshot, {
    findData: async () => await Promise.resolve(found),
    ...overrides,
  });
  return await renderThemed(
    <Native.Provider bridge={bridge}>
      <Window />
    </Native.Provider>,
  );
};

const openFromMore = async (...args: Parameters<typeof renderWindow>) => {
  const rendered = await renderWindow(...args);
  await rendered.getByRole("button", { name: "More" }).click();
  await rendered.getByRole("menuitem", { name: /older Core/ }).click();
  return rendered;
};

const isInView = (el: Element): boolean => {
  const { top, bottom, left, right } = el.getBoundingClientRect();
  return (
    top >= 0 && bottom <= window.innerHeight && left >= 0 && right <= window.innerWidth
  );
};

describe("Older", () => {
  it.each(["macos", "windows"] as const)(
    "should show each part of a long path on %s",
    async (platform) => {
      const { getByRole } = await renderWindow(NEW, [LONG, ONE_WORD], { platform });
      await expect.element(getByRole("option").first()).toBeVisible();
      for (const option of getByRole("option").elements()) {
        expect(isInView(option)).toBe(true);
        expect(option.scrollWidth).toBeLessThanOrEqual(option.clientWidth);
        const path = option.querySelector(".manager-older__path");
        if (path == null) throw new Error("the folder shows no path");
        expect(path.scrollWidth).toBeLessThanOrEqual(path.clientWidth);
        expect(path.getBoundingClientRect().right).toBeLessThanOrEqual(
          option.getBoundingClientRect().right,
        );
      }
    },
  );

  it.each(["macos", "windows"] as const)(
    "should keep the buttons in view with many folders on %s",
    async (platform) => {
      const { getByRole } = await renderWindow(NEW, MANY, { platform });
      const last = getByRole("option").last();
      await expect.element(last).toBeInTheDocument();
      const buttons = ["Choose another folder…", "Start empty", "Use this data"];
      const check = (): void => {
        for (const name of buttons)
          expect(isInView(getByRole("button", { name }).element())).toBe(true);
      };
      check();
      last.element().scrollIntoView();
      expect(isInView(last.element())).toBe(true);
      check();
    },
  );

  it("should show all that can go wrong at once, with the buttons in view", async () => {
    const { getByRole, getByText } = await renderWindow(
      pretendSnapshot("running", {
        state: { ...PRETEND_NEW, disk: { ...PRETEND_DISK, free: Size.gigabytes(31) } },
        snapshot: {
          move: pretendCopy({
            phase: "failed",
            error: "version 0.25 wrote the data, which is too old for this Core",
          }),
        },
      }),
      [{ ...LONG, listen: undefined }],
      { platform: "windows" },
    );
    await expect.element(getByRole("option").first()).toBeVisible();
    for (const el of [
      getByRole("option"),
      getByRole("button", { name: "Choose another folder…" }),
      getByText("Failed to use the older data"),
      getByText("Not enough room for a copy"),
      getByText(/^Afterwards only this computer can connect/),
      getByRole("button", { name: "Start empty" }),
    ])
      expect(isInView(el.element())).toBe(true);
  });

  it("should tell the selected folder from the others", async () => {
    const { getByRole } = await renderWindow(NEW, MANY.slice(0, 2));
    const [first, second] = [0, 1].map((i) => getByRole("option").nth(i));
    await expect.element(first).toBeVisible();
    const color = (el: Element): string => getComputedStyle(el).backgroundColor;
    expect(color(first.element())).not.toBe(color(second.element()));
    await second.click();
    await expect.element(second).toHaveAttribute("aria-selected", "true");
  });

  describe("from More", () => {
    it("should ask what stays behind, and go back on Cancel", async () => {
      const change = vi.fn();
      const { getByRole, getByText } = await openFromMore(IN_USE, [ONE_WORD], {
        change,
      });
      await getByRole("button", { name: "Use this data" }).click();
      expect(change).not.toHaveBeenCalled();
      const dialog = getByRole("alertdialog", {
        name: "Interrupt 3 recordings to use the older data?",
      });
      await expect.element(dialog).toMatchTextContent("stays behind in");
      // None of the tasks starts again, so no single one has the mark.
      await expect.element(getByText("Stays stopped")).not.toBeInTheDocument();
      await getByRole("button", { name: "Cancel" }).click();
      await getByRole("button", { name: "Cancel" }).click();
      await expect.element(getByRole("button", { name: /^Restart/ })).toBeVisible();
    });

    it("should say that it found nothing, and let the person choose", async () => {
      const chooseData = async (): Promise<installation.OlderData> =>
        await Promise.resolve(ONE_WORD);
      const { getByRole, getByText } = await openFromMore(
        pretendSnapshot("running", { state: PRETEND_ENCRYPTED }),
        [],
        { chooseData },
      );
      await expect.element(getByText("No data of an older Core found")).toBeVisible();
      await getByRole("button", { name: "Choose a folder…" }).click();
      await expect.element(getByRole("option")).toBeVisible();
    });

    it("should say why it cannot look", async () => {
      vi.spyOn(console, "error").mockImplementation(() => {});
      const findData = vi.fn().mockRejectedValue("the search did not start");
      const { getByText } = await openFromMore(IN_USE, [], { findData });
      await expect.element(getByText("Can't look for older data")).toBeVisible();
      await expect.element(getByText(/^The search did not start\./)).toBeVisible();
    });

    it("should leave while it still looks", async () => {
      const findData = async (): Promise<never> => await new Promise(() => {});
      const { getByRole } = await openFromMore(IN_USE, [], { findData });
      await getByRole("button", { name: "Cancel" }).click();
      await expect.element(getByRole("button", { name: /^Restart/ })).toBeVisible();
    });
  });

  it("should keep both answers about the password on one line", async () => {
    const state = { ...PRETEND_NEW, setup: { username: "synnax", shared: true } };
    const { getByRole } = await renderWindow(
      pretendSnapshot("running", { state }),
      [],
      { platform: "windows" },
    );
    const keep = getByRole("button", { name: /Keep the current password$/ }).element();
    const set = getByRole("button", { name: /Set password$/ }).element();
    expect(keep.getBoundingClientRect().top).toBe(set.getBoundingClientRect().top);
    expect(isInView(keep) && isInView(set)).toBe(true);
  });
});
