// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/feature/device";
import { renderModalOpener } from "@/platform/modals/testutil";
import { selectFromDropdown } from "@/platform/task/testutil";
import { getBySelector, getInputItem, resizePage } from "@/testutil";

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
    await resizePage(1280, 800);
    const body = await open(key);
    expect(body.scrollHeight).toBeLessThanOrEqual(body.clientHeight);
  });

  it.each([
    ["http", ["Health check GET base path", "Timing 1s timeout", "Requests 6 at once"]],
    [
      "modbus",
      [
        "Timing 1s timeout, 1 retry, no delay",
        "Requests 125 registers, gaps up to 125, multiple writes",
      ],
    ],
    [
      "mqtt",
      ["Session auto client ID, 30s keep alive", "Sparkplug B passive, all groups"],
    ],
    ["opc", ["Timing 5s request, 20min session, 10min channel"]],
    ["websocket", ["Headers and query parameters none", "Messages up to 16 MiB"]],
  ])("should say what the closed sections of a new %s hold", async (key, sections) => {
    await open(key);
    sections.forEach((name) => screen.getByRole("button", { name }));
  });

  describe.each([1280, 900, 480])("in a window %i px wide", (width) => {
    it.each(FORMS)("should fit every field of %s in the width", async (integration) => {
      await resizePage(width, 800);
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

  it.each([1280, 900, 480])(
    "should fit the method of an HTTP login in a window %i px wide",
    async (width) => {
      await resizePage(width, 800);
      const body = await open("http");
      fireEvent.click(screen.getByRole("button", { name: "Username" }));
      expect(body.scrollWidth).toBeLessThanOrEqual(body.clientWidth);
      const label = screen.getByText("Method").getBoundingClientRect();
      ["None", "Username", "Bearer token", "API key", "Basic", "Digest"].forEach(
        (name) =>
          screen
            .getAllByRole("button", { name })
            .forEach((button) =>
              expect(overlap(label, button.getBoundingClientRect()), name).toBe(false),
            ),
      );
    },
  );

  it("should line up the method and the password of an HTTP login", async () => {
    await resizePage(1280, 800);
    await open("http");
    fireEvent.click(screen.getByRole("button", { name: "Username" }));
    const [method, password] = ["Method", "Password"].map(
      (text) => screen.getByText(text).getBoundingClientRect().left,
    );
    expect(method).toBeCloseTo(password, 0);
  });

  it.each(FORMS)("should order the shared fields of %s", async (integration) => {
    const body = await open(integration);
    const labels = [...body.querySelectorAll(".lyra-input-label")].map(
      (label) => label.firstChild?.textContent?.trim() ?? "",
    );
    expect(labels[0]).toBe("Connect from");
    const order = ["Connect from", "Host", "Authentication", "Encryption", "Timeout"];
    const shared = labels.filter((label) => order.includes(label));
    expect(shared).toEqual(order.filter((label) => shared.includes(label)));
    for (const label of ["Authentication", "Encryption"].filter((l) =>
      shared.includes(l),
    ))
      expect(within(getInputItem(label)).getAllByRole("button")[0].textContent).toBe(
        "None",
      );
  });

  it.each(FORMS)(
    "should show no placeholder in a required field of %s",
    async (integration) => {
      const body = await open(integration);
      const required = [...body.querySelectorAll(".lyra-required-indicator")].flatMap(
        (mark) => [
          ...(mark.closest(".lyra-input__item")?.querySelectorAll("input") ?? []),
        ],
      );
      expect(required.map((input) => input.placeholder).join("")).toBe("");
    },
  );

  it.each(["http", "modbus", "mqtt", "opc", "websocket"])(
    "should move no field of %s sideways when its closed sections open",
    async (integration) => {
      // Tall enough for every section, because a scroll bar narrows the fields.
      await resizePage(1280, 2000);
      const body = await open(integration);
      const inputs = [...body.querySelectorAll("input, .lyra-select-btns")];
      const place = () => inputs.map((el) => el.getBoundingClientRect().left);
      const before = place();
      openSections(body);
      expect(body.querySelectorAll("input").length).toBeGreaterThan(
        inputs.filter((el) => el.matches("input")).length,
      );
      expect(place()).toEqual(before);
    },
  );

  // The transport of a Modbus server is the one choice that replaces its address.
  const ENCRYPTED = ["http", "websocket", "kafka", "mqtt", "rtsp", "sift"];

  it.each(ENCRYPTED)(
    "should keep the host and the port of %s in place on each choice",
    async (integration) => {
      // Tall enough for every choice, because a scroll bar narrows the fields.
      await resizePage(1280, 2000);
      const body = await open(integration);
      const anchor = screen.getByText("Connect from");
      const place = () => {
        const from = anchor.getBoundingClientRect();
        return [/^Host \*$/, /^Port/].flatMap((label) => {
          const { left, top, width } = screen
            .getByLabelText(label)
            .getBoundingClientRect();
          return [left - from.left, top - from.top, width];
        });
      };
      const before = place();
      const expectUnmoved = (choice: string | null) =>
        place().forEach((v, i) =>
          expect(v, `after ${choice}`).toBeCloseTo(before[i], 0),
        );
      const choices = () =>
        body.querySelectorAll<HTMLButtonElement>(".lyra-select-btns button");
      for (let i = 0; i < choices().length; i++) {
        const choice = choices()[i];
        fireEvent.click(choice);
        expectUnmoved(choice.textContent);
      }
      await selectFromDropdown("System roots", "Certificate authority");
      expectUnmoved("Certificate authority");
    },
  );

  it.each([
    ["http", "Username"],
    ["kafka", "PLAIN"],
    ["mqtt", "Username"],
    ["rtsp", "Username"],
    ["sift", null],
    ["websocket", "Username"],
  ])(
    "should show every field and section of %s with a login and TLS",
    async (integration, login) => {
      await resizePage(1280, 800);
      const body = await open(integration);
      if (login != null) fireEvent.click(screen.getByRole("button", { name: login }));
      fireEvent.click(screen.getByRole("button", { name: "TLS" }));
      const { bottom } = body.getBoundingClientRect();
      const parts = body.querySelectorAll(
        ".lyra-input-label, .lyra-form-section__header",
      );
      const last = Math.max(...[...parts].map((p) => p.getBoundingClientRect().bottom));
      expect(last).toBeLessThanOrEqual(bottom);
    },
  );

  it.each([
    ["kafka", "PLAIN"],
    ["rtsp", "Username"],
  ])(
    "should leave equal room above and below %s with every choice shown",
    async (integration, login) => {
      await resizePage(1280, 700);
      await open(integration);
      fireEvent.click(screen.getByRole("button", { name: login }));
      fireEvent.click(screen.getByRole("button", { name: "TLS" }));
      await selectFromDropdown("System roots", "Certificate authority");
      const { top, bottom } = getBySelector(
        document,
        ".lyra-modal",
      ).getBoundingClientRect();
      expect(700 - bottom).toBeCloseTo(top, 0);
    },
  );
});
