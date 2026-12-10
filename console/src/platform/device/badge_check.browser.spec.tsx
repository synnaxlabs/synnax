// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Modal } from "@synnaxlabs/lyra/modal";
import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Device } from "@/platform/device";
import { createConsoleWrapper } from "@/testutil";

// The text of el needs no more width than its content box has, to 0.01 px.
const whole = (el: Element): boolean => {
  const range = document.createRange();
  range.selectNodeContents(el);
  const style = getComputedStyle(el);
  const inset =
    parseFloat(style.paddingLeft) +
    parseFloat(style.paddingRight) +
    parseFloat(style.borderLeftWidth) +
    parseFloat(style.borderRightWidth);
  return (
    range.getBoundingClientRect().width <=
    el.getBoundingClientRect().width - inset + 0.01
  );
};

describe("Check: a dialog header with a location badge", () => {
  afterEach(async () => {
    await page.viewport(1280, 800);
  });

  it.each([
    [800, "rack_1"],
    [420, `rack_${"module_".repeat(4)}end`],
    [420, `rack_${"module_".repeat(20)}end`],
    [800, `rack_${"module_".repeat(20)}end`],
  ])(
    "should keep the badge whole %i px wide with a name of %s",
    async (width, name) => {
      await page.viewport(width, 700);
      const { wrapper } = await createConsoleWrapper({ client: null });
      await act(async () => {
        render(
          <Dialog.Frame variant="modal" visible>
            <Modal.Frame>
              <Modal.Header badge={<Device.LocationBadge value="Slot 3" />}>
                {["Configure", name]}
              </Modal.Header>
            </Modal.Frame>
          </Dialog.Frame>,
          { wrapper },
        );
      });
      const badge = document.querySelector(".console-location-badge");
      const text = document.querySelector(".console-location-badge__text");
      const close = screen.getByLabelText("Close");
      expect(badge).not.toBeNull();
      expect(text).not.toBeNull();
      expect(whole(text!)).toBe(true);
      expect(badge!.getBoundingClientRect().right).toBeLessThanOrEqual(
        close.getBoundingClientRect().left,
      );
    },
  );
});
