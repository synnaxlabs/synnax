// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { scheduler } from "@synnaxlabs/x";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { renderModalOpener } from "@/platform/modals/testutil";
import { getBySelector, resizePage } from "@/testutil";

const client = createTestClient();

// A network device has a form. The other hardware has a list of found devices.
const FORMS = Device.INTEGRATIONS.filter((i) => "Connect" in i).map(({ key }) => key);

const nextFrames = async (): Promise<void> => {
  for (let i = 0; i < 2; i++) await scheduler.nextFrame();
};

// These two sit at the resting place of a small modal until a choice adds fields, but
// only a window taller than 800 px has room for that place.
const CASES = [
  ...FORMS.map((form) => [form, 800] as const),
  ["kafka", 900] as const,
  ["rtsp", 900] as const,
];

describe("the place of the connect forms", () => {
  it.each(CASES)(
    "should open %s for its tallest state at %i px",
    async (form, height) => {
      await resizePage(1280, height);
      await renderModalOpener(Device.useConnectModal, [{ integration: form }], {
        client,
      });
      // The first form of the file loads its modules cold.
      await screen.findByText("Cancel", undefined, { timeout: 5_000 });
      const dialog = screen.getByRole("dialog");
      const surface = getBySelector<HTMLElement>(dialog, ".lyra-dialog__dialog");
      await nextFrames();
      const top = surface.offsetTop;
      const moved = () => Math.abs(surface.offsetTop - top);
      const choices = () =>
        surface.querySelectorAll<HTMLButtonElement>(".lyra-select-btns button");
      for (let i = 0; i < choices().length; i++) {
        const choice = choices()[i];
        fireEvent.click(choice);
        await nextFrames();
        expect(moved(), `after ${choice.textContent}`).toBeLessThanOrEqual(1);
        // A resize of the window places the form again, by the height it has now.
        fireEvent(window, new Event("resize"));
        await nextFrames();
        expect(moved(), `placed after ${choice.textContent}`).toBeLessThanOrEqual(1);
      }
    },
  );
});
