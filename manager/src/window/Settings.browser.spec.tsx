// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed, sideGaps } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_NETWORKS,
  PRETEND_SETTINGS,
  PRETEND_SHARED,
  pretendMove,
  pretendSnapshot,
} from "@/native/testutil";
import { Window } from "@/window";

const openSettings = async (
  snapshot: Core.Snapshot,
  overrides?: Partial<Native.Bridge>,
) => {
  // As in `window.rs`, where Windows draws the title bar outside of the page.
  await page.viewport(420, overrides?.platform === "windows" ? 626 : 668);
  const rendered = await renderThemed(
    <Native.Provider bridge={pretend(snapshot, overrides)}>
      <Window />
    </Native.Provider>,
  );
  await rendered.getByRole("button", { name: "Settings" }).click();
  return rendered;
};

const isInView = (el: Element): boolean => {
  const { top, bottom, left, right } = el.getBoundingClientRect();
  return (
    top >= 0 && bottom <= window.innerHeight && left >= 0 && right <= window.innerWidth
  );
};

const idle = pretendSnapshot("running", { state: { activities: [] } });

const withNetworks = (networks: string): Core.Snapshot => {
  const listener = { port: 9090, networks, encrypted: true };
  return pretendSnapshot("running", {
    state: { activities: [], settings: { ...PRETEND_SETTINGS, listener } },
  });
};

describe("Settings", () => {
  it("should keep the place of its fields when the window gets too short", async () => {
    await openSettings(idle);
    const box = document.querySelector(".manager-settings__page");
    const field = document.querySelector(".manager-settings__field");
    if (box == null || field == null) throw new Error("the settings show no fields");
    const measure = () => ({
      ...sideGaps(field, box),
      scrolls: box.scrollHeight > box.clientHeight,
      overflows: box.scrollWidth > box.clientWidth,
    });
    await page.viewport(420, 1600);
    const tall = measure();
    expect(tall).toMatchObject({ scrolls: false, overflows: false });
    await page.viewport(420, 400);
    expect(measure()).toEqual({ ...tall, scrolls: true });
  });

  describe("networks", () => {
    it("should offer this computer, all networks, and each network by name", async () => {
      const change = vi.fn();
      const { getByRole, getByText } = await openSettings(idle, { change });
      await getByText("All networks").click();
      const options = getByRole("option");
      await expect.element(options.first()).toBeVisible();
      expect(options.elements().map((el) => el.textContent.trim())).toEqual([
        "This computer only",
        "All networks",
        "Ethernet192.168.1.20",
        "Wi-Fi10.0.4.17",
      ]);
      for (const el of options.elements()) expect(isInView(el)).toBe(true);
      await getByRole("option", { name: /^Wi-Fi/ }).click();
      await getByRole("button", { name: "Save and restart" }).click();
      expect(change).toHaveBeenCalledExactlyOnceWith({
        type: "set",
        networks: "10.0.4.0/22",
      });
    });

    it("should show the network of the Core by its name", async () => {
      const { getByText } = await openSettings(withNetworks("192.168.1.0/24"));
      const name = getByText("Ethernet");
      await expect.element(name).toBeVisible();
      expect(name.element().scrollWidth).toBeLessThanOrEqual(
        name.element().clientWidth,
      );
    });

    it("should keep a network that the computer is not on now", async () => {
      const { getByRole, getByText } = await openSettings(
        withNetworks("172.16.0.0/12"),
      );
      await getByText("172.16.0.0/12").click();
      await expect.element(getByRole("option", { name: /^Wi-Fi/ })).toBeVisible();
      await getByRole("option", { name: /^All networks/ }).click();
      await getByText("All networks").click();
      await expect
        .element(getByRole("option", { name: "172.16.0.0/12" }))
        .toBeVisible();
    });

    it("should still offer the rest when the system names no network", async () => {
      const error = vi.spyOn(console, "error").mockImplementation(() => {});
      const { getByRole, getByText } = await openSettings(idle, {
        readNetworks: async () => await Promise.reject(new Error("no answer")),
      });
      await getByText("All networks").click();
      await expect
        .element(getByRole("option", { name: "This computer only" }))
        .toBeVisible();
      expect(getByRole("option").elements()).toHaveLength(2);
      expect(error).toHaveBeenCalledOnce();
      error.mockRestore();
    });
  });

  it("should end each control on the same edge", async () => {
    const { getByRole, container } = await openSettings(idle);
    const right = (el: Element | null | undefined): number => {
      if (el == null) throw new Error("the page has no such control");
      return el.getBoundingClientRect().right;
    };
    const reserve = getByRole("textbox", { name: "Free space to keep" });
    const edge = right(reserve.element().closest(".manager-settings__number"));
    expect(right(container.querySelector(".manager-settings__security"))).toBeCloseTo(
      edge,
      0,
    );
    const boxes = container.querySelectorAll(".lyra-input__checkbox-indicator");
    expect(boxes).toHaveLength(3);
    for (const box of boxes) expect(right(box)).toBeCloseTo(edge, 0);
  });

  it.each<[string, Core.Snapshot]>([
    ["interrupts recordings", pretendSnapshot("running", { state: PRETEND_SHARED })],
    ["starts the Core", pretendSnapshot("stopped", { state: PRETEND_SHARED })],
    ["cannot start the Core", pretendSnapshot("held", { state: PRETEND_SHARED })],
  ])("should keep the buttons in view when a save %s", async (_, snapshot) => {
    const { getByRole, getByLabelText, container } = await openSettings(snapshot, {
      platform: "windows",
    });
    await getByLabelText("Detailed log").click();
    for (const name of ["Discard", /Save and/]) {
      const button = getByRole("button", { name }).element();
      expect(isInView(button)).toBe(true);
      expect(button.scrollWidth).toBeLessThanOrEqual(button.clientWidth);
    }
    const all = container.querySelector(".manager-window") ?? container;
    expect(all.scrollHeight).toBeLessThanOrEqual(all.clientHeight);
    expect(all.scrollWidth).toBeLessThanOrEqual(all.clientWidth);
  });

  it("should keep each note in the card of its field", async () => {
    const { container, getByRole, getByLabelText } = await openSettings(idle);
    await getByRole("textbox", { name: "Port" }).fill("9091");
    await userEvent.keyboard("{Enter}");
    await getByRole("textbox", { name: "Free space to keep" }).fill("0");
    await userEvent.keyboard("{Enter}");
    await getByLabelText("Updates from the Console").click();
    const notes = [...container.querySelectorAll(".manager-settings__note")];
    expect(notes).toHaveLength(4);
    let above = 0;
    for (const note of notes) {
      const card = note.closest(".manager-page__card")?.getBoundingClientRect();
      const { top, bottom } = note.getBoundingClientRect();
      expect(top, note.textContent).toBeGreaterThanOrEqual(above);
      expect(bottom, note.textContent).toBeLessThanOrEqual(card?.bottom ?? 0);
      above = bottom;
    }
  });

  it.each<[string, Partial<Core.Snapshot>]>([
    ["goes on", { move: pretendMove() }],
    [
      "failed",
      {
        request: {
          change: { type: "move" },
          error:
            "other accounts can move the folder /Volumes/Data. Choose a folder that only administrators can change",
        },
      },
    ],
  ])("should reach each setting while a move %s", async (_, snapshot) => {
    const { container, getByLabelText } = await openSettings({ ...idle, ...snapshot });
    const note = container.querySelector(".manager-settings__note");
    const card = note?.closest(".manager-page__card");
    expect(note?.getBoundingClientRect().bottom).toBeLessThanOrEqual(
      card?.getBoundingClientRect().bottom ?? 0,
    );
    const last = getByLabelText("Detailed log").element();
    last.scrollIntoView();
    expect(isInView(last)).toBe(true);
  });

  it("should cut no label, description, or note", async () => {
    const networks = PRETEND_NETWORKS[1].network;
    const { container, getByLabelText, getByText } = await openSettings(
      withNetworks(networks),
    );
    await getByLabelText("Updates from the Console").click();
    await expect.element(getByText("Not saved yet")).toBeVisible();
    for (const el of container.querySelectorAll(
      ".manager-settings__text small, .manager-settings__text p, .manager-settings__note",
    ))
      expect(el.scrollWidth, el.textContent).toBeLessThanOrEqual(el.clientWidth);
  });
});
