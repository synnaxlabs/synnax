// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { renderModalOpener } from "@/platform/modals/testutil";
import { getBySelector, setViewport } from "@/testutil";

const client = createTestClient();

// A network device has a form. The other hardware has a list of found devices.
const FORMS = Device.INTEGRATIONS.filter((i) => "Connect" in i).map(({ key }) => key);

const open = async (integration: string): Promise<HTMLElement> => {
  await renderModalOpener(Device.useConnectModal, [{ integration }], { client });
  await screen.findByText("Connect from");
  return getBySelector<HTMLElement>(screen.getByRole("dialog"), ".lyra-modal__body");
};

const openSections = (body: HTMLElement): void =>
  body
    .querySelectorAll(".lyra-form-section__header[aria-expanded='false']")
    .forEach((header) => fireEvent.click(header));

const overlap = (a: DOMRect, b: DOMRect): boolean =>
  a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;

describe("the layout of the connect forms", () => {
  it.each(FORMS)("should show all of %s with no scroll when it opens", async (key) => {
    await setViewport(1280, 800);
    const body = await open(key);
    expect(body.scrollHeight).toBeLessThanOrEqual(body.clientHeight);
  });

  describe.each([1280, 900, 480])("in a window %i px wide", (width) => {
    it.each(FORMS)("should fit every field of %s in the width", async (integration) => {
      await setViewport(width, 800);
      const body = await open(integration);
      openSections(body);
      expect(body.scrollWidth).toBeLessThanOrEqual(body.clientWidth);
      const labels = [...body.querySelectorAll(".lyra-input-label")].map((l) => ({
        text: l.textContent,
        rect: l.getBoundingClientRect(),
      }));
      expect(labels.length).toBeGreaterThan(1);
      labels.forEach((a, i) =>
        labels
          .slice(i + 1)
          .forEach((b) =>
            expect(overlap(a.rect, b.rect), `${a.text} and ${b.text}`).toBe(false),
          ),
      );
    });
  });
});
