// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { setTimeout } from "node:timers/promises";

import { forms } from "./forms.ts";
import type { Scenario } from "./scenario.ts";

const MODAL = ".lyra-dialog__dialog.lyra--modal.lyra--visible";

// Longer than the motion of a modal, so each change ends before the next one starts.
const PAUSE = 250;
const CHANGES = 10;

/** The largest connect form, and the one that grows most, over a large schematic. */
export const modals: Scenario = {
  create: forms.create,
  open: async (page) => {
    await page.locator(".react-flow__node").first().waitFor();
    const modal = page.locator(MODAL);
    const clear = async () => {
      await page.keyboard.press("Escape");
      await modal.waitFor({ state: "hidden" });
    };
    const find = async (command: string) => {
      await clear();
      await page.keyboard.press("ControlOrMeta+Shift+P");
      await page.keyboard.type(command);
      await page.locator(".lyra-list__item", { hasText: command }).first().waitFor();
    };
    const submit = async (label: string) => {
      await page.keyboard.press("Enter");
      await modal.getByText(label, { exact: true }).waitFor();
    };
    return [
      {
        name: "open from palette",
        steps: 1,
        reset: () => find("Connect HTTP server"),
        act: () => submit("Base path"),
      },
      {
        name: "next step",
        steps: 1,
        reset: async () => {
          await find("Connect device");
          await submit("HTTP server");
        },
        act: async () => {
          await modal.getByText("HTTP server", { exact: true }).click();
          await modal.getByText("Base path", { exact: true }).waitFor();
        },
      },
      {
        name: "change size",
        steps: CHANGES,
        smooth: true,
        reset: async () => {
          await find("Connect OPC UA server");
          await submit("Mode");
        },
        act: async () => {
          for (let i = 0; i < CHANGES; i++) {
            // Sign adds the certificate fields. The login can have a None too, above
            // the one of the mode.
            const name = i % 2 === 0 ? "Sign" : "None";
            await modal.getByRole("button", { name, exact: true }).last().click();
            await setTimeout(PAUSE);
          }
        },
      },
    ];
  },
};
