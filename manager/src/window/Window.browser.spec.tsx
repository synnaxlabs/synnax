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
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend, pretendSnapshot, pretendUpdate } from "@/native/testutil";
import { Window } from "@/window";

const renderWindow = async (snapshot: Core.Snapshot) => {
  await page.viewport(420, 564);
  return await renderThemed(
    <Native.Provider bridge={pretend(snapshot)}>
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

  it("should show a Core that works in full, with no scroll", async () => {
    const { container } = await renderWindow(
      pretendSnapshot("running", { snapshot: { fileVault: true } }),
    );
    const groups = container.querySelector(".manager-window__groups");
    if (groups == null) throw new Error("the window has no groups");
    expect(groups.scrollHeight).toBeLessThanOrEqual(groups.clientHeight);
  });

  it("should reach every note when the window has no room for all of them", async () => {
    const { getByRole } = await renderWindow(
      pretendSnapshot("running", {
        snapshot: {
          request: { change: { type: "stop" }, error: "the service hangs" },
          iconHidden: true,
          fileVault: true,
        },
      }),
    );
    // Three recordings show whole, with no scroll of their own.
    const list = getByRole("list", { name: "Recording now" }).element();
    expect(isInView(list)).toBe(true);
    const group = list.parentElement;
    if (group == null) throw new Error("the list has no group");
    expect(group.scrollHeight).toBeLessThanOrEqual(group.clientHeight);
    const show = getByRole("button", { name: "Show icon" }).element();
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
