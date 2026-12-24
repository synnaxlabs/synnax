// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Bar } from "@/app/nav/bar";
import { renderBar, withActiveProject } from "@/app/nav/bar/testutil";
import { Session } from "@/session";
import { getIconButton, type TestStore } from "@/testutil";

const navState = (window: Partial<typeof Session.Nav.ZERO_WINDOW_STATE> = {}) => ({
  [Session.Nav.SLICE_NAME]: {
    version: 0 as const,
    windows: { [MAIN_WINDOW]: { ...Session.Nav.ZERO_WINDOW_STATE, ...window } },
  },
});

// Access-gated nav items appear only once their access query resolves against the Core,
// so wait for the gated "range" item before asserting.
const findItem = async (
  container: HTMLElement,
  icon: string,
): Promise<HTMLButtonElement> => await waitFor(() => getIconButton(container, icon));

const left = (store: TestStore) =>
  store.getState()[Session.Nav.SLICE_NAME].windows[MAIN_WINDOW]?.left;
const bottom = (store: TestStore) =>
  store.getState()[Session.Nav.SLICE_NAME].windows[MAIN_WINDOW]?.bottom;

describe("app/nav/bar/Left", () => {
  describe("rendering", () => {
    it("should render a nav button for each access-granted toolbar", async () => {
      const { container } = await renderBar(<Bar.Left />, withActiveProject());
      for (const icon of [
        "device",
        "task",
        "arc",
        "range",
        "channel",
        "visualizations",
      ])
        await findItem(container, icon);
    });

    it("should render the focused tab's toolbar in the bottom section", async () => {
      const { container } = await renderBar(<Bar.Left />, withActiveProject());
      await findItem(container, "component");
    });
  });

  describe("keys", () => {
    const pressR = () => fireEvent.keyDown(document.body, { key: "r", code: "KeyR" });

    it("should open a toolbar on its key", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      await findItem(container, "range");
      pressR();
      await waitFor(() => expect(left(store).selected).toBe("range"));
      expect(left(store).hover).toBe(true);
    });

    it("should pin a toolbar on a second press within 300 ms", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      await findItem(container, "range");
      pressR();
      pressR();
      await waitFor(() => expect(left(store).selected).toBe("range"));
      expect(left(store).hover).toBe(false);
    });

    it("should keep a toolbar pinned on a third quick press", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      await findItem(container, "range");
      pressR();
      pressR();
      pressR();
      await waitFor(() => expect(left(store).selected).toBe("range"));
      expect(left(store).hover).toBe(false);
    });

    it("should close a toolbar on a second press after 300 ms", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      await findItem(container, "range");
      pressR();
      await waitFor(() => expect(left(store).selected).toBe("range"));
      await sleep.sleep(TimeSpan.milliseconds(350));
      pressR();
      await waitFor(() => expect(left(store).selected).toBeUndefined());
    });

    it("should show each toolbar's key on its item", async () => {
      const { container } = await renderBar(<Bar.Left />, withActiveProject());
      expect((await findItem(container, "range")).textContent).toContain("R");
    });
  });

  describe("left selection", () => {
    it("should dispatch selectLeft and pin the item when clicked", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      fireEvent.click(await findItem(container, "range"));
      await waitFor(() => expect(left(store).selected).toBe("range"));
      expect(left(store).hover).toBe(false);
    });

    it("should deselect when the pinned item is clicked again", async () => {
      const { container, store } = await renderBar(
        <Bar.Left />,
        withActiveProject(
          navState({
            left: { ...Session.Nav.ZERO_WINDOW_STATE.left, selected: "range" },
          }),
        ),
      );
      fireEvent.click(await findItem(container, "range"));
      await waitFor(() => expect(left(store).selected).toBeUndefined());
    });

    it("should mark the selected item with the selected class", async () => {
      const { container } = await renderBar(
        <Bar.Left />,
        withActiveProject(
          navState({
            left: { ...Session.Nav.ZERO_WINDOW_STATE.left, selected: "range" },
          }),
        ),
      );
      const button = await findItem(container, "range");
      expect(button.classList.contains("lyra--selected")).toBe(true);
    });
  });

  describe("bottom selection", () => {
    it("should dispatch selectBottom and show the bottom drawer when clicked", async () => {
      const { container, store } = await renderBar(<Bar.Left />, withActiveProject());
      fireEvent.click(await findItem(container, "component"));
      await waitFor(() => expect(bottom(store).visible).toBe(true));
    });

    it("should mark the bottom item selected when the drawer is visible", async () => {
      const { container } = await renderBar(
        <Bar.Left />,
        withActiveProject(
          navState({
            bottom: { ...Session.Nav.ZERO_WINDOW_STATE.bottom, visible: true },
          }),
        ),
      );
      const button = await findItem(container, "component");
      expect(button.classList.contains("lyra--selected")).toBe(true);
    });
  });
});
