// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { CSS } from "@/css";
import { Form } from "@/form";
import { computed, renderThemed, resolve } from "@/styletest";

const schema = z.object({
  name: z.string(),
  timeout: z.number().min(1, "Timeout must be 1 or more"),
  retries: z.number(),
  limit: z.number(),
});

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

const DEFAULTS: Values = { name: "", timeout: 1, retries: 3, limit: 6 };

const TIMING = [path.timeout, path.retries];

const REQUESTS = [path.limit];

type Get = Form.ContextValue["get"];

const summarizeTiming = (get: Get): string =>
  `${get(path.timeout).value}s timeout, ${get(path.retries).value} retries`;

const summarizeRequests = (get: Get): string => `${get(path.limit).value} at once`;

interface RenderOptions {
  width?: number;
  /** Makes the form scroll past this height. */
  height?: number;
  /** Fails the check of the Requests section. */
  failed?: boolean;
}

const renderForm = async (
  values: Partial<Values> = {},
  { width = 800, height, failed }: RenderOptions = {},
) => {
  let form: Form.UseReturn<typeof schema> | undefined;
  const Harness = (): ReactElement => {
    form = Form.use<typeof schema>({ values: { ...DEFAULTS, ...values }, schema });
    return (
      <Form.Form<typeof schema> {...form}>
        <Form.Sections style={{ width, height, padding: 40, overflow: "auto" }}>
          <Form.Section title="Connection">
            <Form.TextField path={path.name} label="A long name" />
          </Form.Section>
          <Form.OptionalSection
            title="Timing"
            paths={TIMING}
            summarize={summarizeTiming}
            defaults={DEFAULTS}
          >
            <Form.NumericField path={path.timeout} label="Timeout" />
            <Form.NumericField path={path.retries} label="Retries" />
          </Form.OptionalSection>
          <Form.OptionalSection
            title="Requests"
            paths={REQUESTS}
            summarize={summarizeRequests}
            defaults={DEFAULTS}
            failed={failed}
          >
            <Form.NumericField path={path.limit} label="Limit" />
          </Form.OptionalSection>
        </Form.Sections>
      </Form.Form>
    );
  };
  const screen = await renderThemed(<Harness />);
  return {
    ...screen,
    form: () => form!,
    timing: screen.getByRole("button", { name: /^Timing/ }),
    requests: screen.getByRole("button", { name: /^Requests/ }),
  };
};

const rectOf = (el: Element): DOMRect => el.getBoundingClientRect();

describe("Form.OptionalSection", () => {
  it("should start closed and say what its fields hold", async () => {
    const { timing, getByLabelText } = await renderForm();
    await expect.element(timing).toHaveAttribute("aria-expanded", "false");
    await expect.element(timing).toHaveAccessibleName("Timing 1s timeout, 3 retries");
    expect(getByLabelText("Timeout").query()).toBeNull();
  });

  it("should show its fields, and no summary, once it opens", async () => {
    const { timing, getByLabelText } = await renderForm({ retries: 5 });
    await timing.click();
    await expect.element(getByLabelText("Timeout")).toBeVisible();
    await expect.element(timing).toHaveAccessibleName("Timing");
    await timing.click();
    expect(getByLabelText("Timeout").query()).toBeNull();
  });

  it("should count the fields that differ from the defaults", async () => {
    const { timing, requests } = await renderForm({ timeout: 2, retries: 5 });
    await expect
      .element(timing)
      .toHaveAccessibleName("Timing 2s timeout, 5 retries 2 changed");
    await expect.element(requests).toHaveAccessibleName("Requests 6 at once");
  });

  it("should follow a change to one of its fields", async () => {
    const { timing, form } = await renderForm();
    act(() => form().set(path.retries, 4));
    await expect
      .element(timing)
      .toHaveAccessibleName("Timing 1s timeout, 4 retries 1 changed");
  });

  it("should open on an error, and stay open after the fix", async () => {
    const { timing, requests, form } = await renderForm({ timeout: 0 });
    act(() => void form().validate());
    await expect.element(timing).toHaveAttribute("aria-expanded", "true");
    await expect.element(requests).toHaveAttribute("aria-expanded", "false");
    act(() => form().set(path.timeout, 1));
    await expect.element(timing).toHaveAttribute("aria-expanded", "true");
  });

  it("should open when a check of the whole section failed", async () => {
    const { timing, requests } = await renderForm({}, { failed: true });
    await expect.element(requests).toHaveAttribute("aria-expanded", "true");
    await expect.element(timing).toHaveAttribute("aria-expanded", "false");
  });

  it("should show the error of a hidden field in time for focusFirstError", async () => {
    const { timing, form, getByLabelText } = await renderForm({ timeout: 0 });
    await expect.element(timing).toHaveAttribute("aria-expanded", "false");
    expect(await form().validateAsync()).toBe(false);
    expect(() => Form.focusFirstError(form())).not.toThrow();
    await expect.element(getByLabelText("Timeout")).toBeVisible();
  });

  it("should not close while a field has an error", async () => {
    const { timing, form } = await renderForm({ timeout: 0 });
    act(() => void form().validate());
    await timing.click();
    await expect.element(timing).toHaveAttribute("aria-expanded", "true");
  });

  it("should scroll its fields, and room under them, into view", async () => {
    const { requests } = await renderForm({}, { height: 200 });
    await requests.click();
    const form = requests.element().closest(`.${CSS.B("form-sections")}`)!;
    const fields = requests.element().nextElementSibling!;
    const room = parseFloat(getComputedStyle(fields).scrollMarginBottom);
    expect(room).toBeGreaterThan(0);
    expect(rectOf(form).bottom - rectOf(fields).bottom).toBeCloseTo(room, 0);
  });

  it("should start its title on the edge of the other titles, the caret before it", async () => {
    const { timing, getByText } = await renderForm();
    const plain = rectOf(getByText("Connection").element());
    const title = rectOf(getByText("Timing", { exact: true }).element());
    expect(title.left).toBeCloseTo(plain.left, 1);
    const caret = timing.element().querySelector(`.${CSS.B("caret-disclosure")}`)!;
    expect(rectOf(caret).right).toBeLessThan(title.left);
    expect(computed(caret, "color")).toBe(resolve("var(--pluto-gray-l9)"));
  });

  it("should line up its controls with those of the other sections", async () => {
    const { timing, getByLabelText } = await renderForm();
    await timing.click();
    const name = getByLabelText("A long name").element().closest(".lyra-input")!;
    const timeout = getByLabelText("Timeout").element().closest(".lyra-input")!;
    expect(rectOf(timeout).left).toBeCloseTo(rectOf(name).left, 1);
  });

  it("should put closed sections close together, and space after an open one", async () => {
    const { timing, requests } = await renderForm();
    const space = (above: Element): number =>
      rectOf(requests.element()).top - rectOf(above).bottom;
    const closed = space(timing.element());
    await timing.click();
    const fields = timing.element().nextElementSibling!;
    expect(space(fields)).toBeGreaterThan(closed);
  });

  it("should cut the summary, never the count, when the header is short", async () => {
    const { timing, getByText } = await renderForm({ retries: 4 }, { width: 260 });
    const summary = getByText(/s timeout/).element();
    expect(summary.scrollWidth).toBeGreaterThan(summary.clientWidth);
    const count = rectOf(getByText("1 changed").element());
    expect(count.left).toBeGreaterThan(rectOf(summary).right);
    expect(count.right).toBeLessThanOrEqual(rectOf(timing.element()).right + 0.5);
  });
});
