// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, TimeSpan } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { assert, describe, expect, it } from "vitest";
import { server } from "vitest/browser";
import * as z from "zod";

import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import { Form } from "@/form";
import { Input } from "@/input";
import { Select } from "@/select";
import {
  computed,
  renderThemed,
  resolve,
  scrollGaps,
  withScrollbars,
} from "@/styletest";

const renderSections = async (
  x: boolean,
): Promise<{ inputs: Element[]; sections: Element[] }> => {
  const { getByRole, getByText } = await renderThemed(
    <Form.Sections x={x}>
      <Form.Section title="General">
        <Input.Item label="Name">
          <Input.Text value="" onChange={() => {}} />
        </Input.Item>
      </Form.Section>
      <Form.Section title="Timing">
        <Input.Item label="A much longer label">
          <Input.Text value="" onChange={() => {}} />
        </Input.Item>
      </Form.Section>
    </Form.Sections>,
  );
  return {
    inputs: getByRole("textbox")
      .elements()
      .map((input) => input.closest(`.${CSS.B("input")}`)!),
    sections: ["General", "Timing"].map((title) =>
      getByText(title)
        .element()
        .closest(`.${CSS.B("form-section")}`)!,
    ),
  };
};

describe("Form", () => {
  describe("stacked sections", () => {
    it("should line up every control in one column past the widest label", async () => {
      const { inputs } = await renderSections(false);
      const [a, b] = inputs.map((el) => el.getBoundingClientRect());
      expect(a.left).toBe(b.left);
      const label = document.getElementById(
        inputs[1].querySelector("input")!.getAttribute("aria-labelledby")!,
      )!;
      expect(label.getBoundingClientRect().right).toBeLessThanOrEqual(b.left);
    });

    it("should line up an aligned child with the controls, not the labels", async () => {
      const { getByRole, getByText } = await renderThemed(
        <Form.Sections>
          <Form.Section title="General">
            <Input.Item label="A long label">
              <Input.Text value="" onChange={() => {}} />
            </Input.Item>
            <Form.Aligned>
              <span>Aligned note</span>
            </Form.Aligned>
          </Form.Section>
        </Form.Sections>,
      );
      const input = getByRole("textbox")
        .element()
        .closest(`.${CSS.B("input")}`)!;
      const aligned = getByText("Aligned note").element();
      expect(aligned.getBoundingClientRect().left).toBe(
        input.getBoundingClientRect().left,
      );
    });

    it("should keep a vertical box whole, so the next field starts below it", async () => {
      const { getByText } = await renderThemed(
        <Form.Sections>
          <Form.Section title="General">
            <Flex.Box y>
              <Input.Item label="Certificate">
                <Input.Text value="" onChange={() => {}} />
              </Input.Item>
              <span>Box note</span>
            </Flex.Box>
            <Input.Item label="Validate">
              <Input.Text value="" onChange={() => {}} />
            </Input.Item>
          </Form.Section>
        </Form.Sections>,
      );
      const note = getByText("Box note").element().getBoundingClientRect();
      const label = getByText("Validate").element().getBoundingClientRect();
      expect(label.top).toBeGreaterThanOrEqual(note.bottom);
    });

    it("should rule a hairline after each section title", async () => {
      const { sections } = await renderSections(false);
      const header = sections[0].querySelector(`.${CSS.BE("form-section", "header")}`)!;
      expect(getComputedStyle(header, "::after").backgroundColor).toBe(
        resolve("var(--pluto-gray-l6)"),
      );
    });

    describe("rows", () => {
      const field = (label: string): ReactElement => (
        <Input.Item label={label}>
          <Input.Numeric value={0} onChange={() => {}} />
        </Input.Item>
      );

      const textField = (label: string): ReactElement => (
        <Input.Item label={label}>
          <Input.Text value="" onChange={() => {}} />
        </Input.Item>
      );

      const rect = (label: string): { label: DOMRect; control: DOMRect } => {
        const el = [...document.querySelectorAll(`.${CSS.B("input-label")}`)].find(
          (l) => l.textContent.trim() === label,
        )!;
        return {
          label: el.getBoundingClientRect(),
          control: el.nextElementSibling!.firstElementChild!.getBoundingClientRect(),
        };
      };

      it("should keep the first label in the label column and the rest on its line", async () => {
        await renderThemed(
          <Form.Sections>
            <Form.Section>
              {textField("Transport")}
              <Flex.Box x>
                {textField("Host")}
                {field("Port")}
              </Flex.Box>
            </Form.Section>
          </Form.Sections>,
        );
        const transport = rect("Transport");
        const host = rect("Host");
        const port = rect("Port");
        expect(host.label.left).toBe(transport.label.left);
        expect(host.control.left).toBe(transport.control.left);
        expect(port.label.top).toBe(host.label.top);
        expect(port.label.left).toBeGreaterThan(host.control.right);
        expect(port.control.right).toBe(transport.control.right);
      });

      it("should give a number field one width wherever it sits", async () => {
        await renderThemed(
          <Form.Sections>
            <Form.Section>
              {textField("Host")}
              {field("Unit ID")}
              <Flex.Box x>
                {field("Timeout")}
                {field("Retries")}
              </Flex.Box>
            </Form.Section>
          </Form.Sections>,
        );
        const unit = rect("Unit ID").control;
        expect(unit.width).toBeLessThan(rect("Host").control.width);
        expect(rect("Timeout").control.width).toBe(unit.width);
        expect(rect("Retries").control.width).toBe(unit.width);
      });

      it("should line up the later fields of every row", async () => {
        await renderThemed(
          <Form.Sections>
            <Form.Section>
              <Flex.Box x>
                {field("Timeout")}
                {field("Retries")}
                {field("Request delay")}
              </Flex.Box>
              <Flex.Box x>
                {field("Max registers")}
                {field("Max gap")}
              </Flex.Box>
            </Form.Section>
          </Form.Sections>,
        );
        const delay = rect("Request delay");
        const gap = rect("Max gap");
        expect(gap.label.left).toBe(delay.label.left);
        expect(gap.control.left).toBe(delay.control.left);
        expect(rect("Retries").label.left).toBeGreaterThan(
          rect("Timeout").control.right,
        );
      });

      it("should keep the width of a number field in the control of another", async () => {
        await renderThemed(
          <Form.Sections>
            <Form.Section>
              {textField("Units")}
              <Input.Item label="Scale">
                <Flex.Box x align="center">
                  <Input.Numeric value={1} onChange={() => {}} />
                  {field("Offset")}
                </Flex.Box>
              </Input.Item>
              {field("Retries")}
            </Form.Section>
          </Form.Sections>,
        );
        const offset = rect("Offset");
        expect(offset.control.width).toBe(rect("Retries").control.width);
        expect(offset.control.width).toBeLessThan(rect("Units").control.width);
        expect(offset.control.left).toBeGreaterThan(offset.label.right);
      });

      it("should keep the first control when the later fields do not fit", async () => {
        await renderThemed(
          <div style={{ width: "60rem" }}>
            <Form.Sections>
              <Form.Section>
                <Flex.Box x>
                  {field("Timeout")}
                  {field("Retries")}
                  {field("Request delay")}
                </Flex.Box>
              </Form.Section>
            </Form.Sections>
          </div>,
        );
        const timeout = rect("Timeout").control;
        expect(timeout.width).toBeGreaterThan(0);
        expect(rect("Retries").label.left).toBeGreaterThan(timeout.right);
      });

      const lines = (width: string, name?: string): ReactElement => (
        <div style={{ width, container: `${name ?? "none"} / inline-size` }}>
          <Form.Sections>
            <Form.Section>
              <Flex.Box x>
                {textField("Host")}
                {field("Port")}
              </Flex.Box>
              <Form.Pair>
                {field("Timeout")}
                {field("Retries")}
              </Form.Pair>
              <Form.Pair>
                <Input.Item label="FD">
                  <Input.Checkbox value onChange={() => {}} />
                </Input.Item>
                {field("Data bitrate")}
              </Form.Pair>
              <Input.Item label="Username">
                <Form.Halves>
                  <Input.Text value="" onChange={() => {}} />
                  {textField("Password")}
                </Form.Halves>
              </Input.Item>
              <Input.Item label="Encryption">
                <Form.Halves>
                  <Input.Text value="" onChange={() => {}} />
                </Form.Halves>
              </Input.Item>
            </Form.Section>
          </Form.Sections>
        </div>
      );

      it("should start the second field of every pair right after the first", async () => {
        await renderThemed(lines("150rem"));
        const timeout = rect("Timeout");
        const retries = rect("Retries");
        const bitrate = rect("Data bitrate");
        expect(retries.label.top).toBe(timeout.label.top);
        expect(retries.label.left).toBeGreaterThan(timeout.control.right);
        expect(retries.label.left - timeout.control.right).toBeLessThan(
          timeout.control.width,
        );
        expect(retries.control.width).toBe(timeout.control.width);
        expect(bitrate.label.top).toBe(rect("FD").label.top);
        expect(bitrate.label.left).toBe(retries.label.left);
        expect(bitrate.control.left).toBe(retries.control.left);
      });

      it("should split a control into equal halves", async () => {
        await renderThemed(lines("150rem"));
        const [username, encryption] = [
          ...document.querySelectorAll(`.${CSS.BE("form-section", "halves")}`),
        ].map((halves) => halves.firstElementChild!.getBoundingClientRect());
        const password = rect("Password");
        expect(username.left).toBe(rect("Host").control.left);
        expect(password.control.top).toBe(username.top);
        expect(password.control.width).toBeCloseTo(username.width, 0);
        expect(password.control.right).toBeCloseTo(rect("Port").control.right, 0);
        expect(password.label.left).toBeGreaterThan(username.right);
        expect(password.label.right).toBeLessThan(password.control.left);
        // A second field that comes or goes leaves the first in place.
        expect(encryption.left).toBe(username.left);
        expect(encryption.width).toBeCloseTo(username.width, 0);
      });

      it("should put every field on its own line in a narrow form", async () => {
        await renderThemed(lines("70rem", "form"));
        const labels = ["Host", "Port", "Timeout", "Retries", "FD", "Data bitrate"];
        const rects = labels.map(rect);
        rects.slice(1).forEach(({ label, control }, i) => {
          expect(label.top).toBeGreaterThan(rects[i].label.top);
          expect(label.left).toBe(rects[0].label.left);
          expect(control.left).toBe(rects[0].control.left);
        });
      });
    });

    it("should keep a multiple select of many tags inside the sections", async () => {
      const names = Array.from(
        { length: 8 },
        (_, i) => `sy_node_1_metrics_${i}_percent`,
      );
      const { container } = await renderThemed(
        <div style={{ width: "80rem" }}>
          <Form.Sections>
            <Form.Section>
              <Input.Item label="Channels">
                <Dialog.Frame>
                  <Select.Frame<string, undefined>
                    multiple
                    value={names}
                    onChange={() => {}}
                  >
                    <Select.MultipleTrigger />
                  </Select.Frame>
                </Dialog.Frame>
              </Input.Item>
            </Form.Section>
          </Form.Sections>
        </div>,
      );
      const sections = container.querySelector(`.${CSS.B("form-sections")}`)!;
      const tags = container.querySelector<HTMLElement>(`.${CSS.B("tags")}`)!;
      await expect.poll(() => tags.hasAttribute("data-stacked")).toBe(true);
      expect(tags.getBoundingClientRect().right).toBeLessThanOrEqual(
        sections.getBoundingClientRect().right,
      );
    });
  });

  describe("side by side sections", () => {
    it("should keep the place of its fields when a section starts to scroll", async () => {
      await withScrollbars(async () => {
        const [section] = (await renderSections(true)).sections;
        const body = section.querySelector(`.${CSS.BE("form-section", "body")}`);
        assert(section instanceof HTMLElement && body != null);
        const { fits, scrolls } = scrollGaps(body, section);
        expect(scrolls).toEqual(fits);
        // Only WebKit shows a scroll bar here.
        if (server.browser === "webkit") expect(fits.right).toBe(fits.left);
      });
    });

    it("should place each section after the last with a divider", async () => {
      const { sections } = await renderSections(true);
      const [a, b] = sections.map((el) => el.getBoundingClientRect());
      expect(b.left).toBeGreaterThanOrEqual(a.right);
      expect(computed(sections[1], "border-left-color")).toBe(
        resolve("var(--pluto-gray-l6)"),
      );
      expect(computed(sections[0], "border-left-style")).toBe("none");
    });
  });
});

describe("Form", () => {
  describe("TimeSpanField", () => {
    const spanSchema = z.object({
      timeoutMs: z.number(),
      keepAlive: z.number().optional(),
    });
    const span = deep.path<z.infer<typeof spanSchema>>();
    const SpanForm = (props: PropsWithChildren): ReactElement => {
      const methods = Form.use<typeof spanSchema>({
        values: { timeoutMs: 1500, keepAlive: 30 },
        schema: spanSchema,
      });
      return <Form.Form<typeof spanSchema> {...methods}>{props.children}</Form.Form>;
    };
    const edit = (input: HTMLElement, value: string): void => {
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };

    it("should show and store the number in its unit", () => {
      const c = render(
        <Form.TimeSpanField path={span.timeoutMs} unit={TimeSpan.MILLISECOND} />,
        { wrapper: SpanForm },
      );
      const input = c.getByDisplayValue("1s 500ms");
      edit(input, "250");
      expect(c.getByDisplayValue("250ms")).toBeTruthy();
    });

    it("should name the bound a span crosses", () => {
      const c = render(
        <Form.TimeSpanField
          path={span.timeoutMs}
          label="Timeout"
          unit={TimeSpan.MILLISECOND}
          bounds={{ upper: TimeSpan.MINUTE }}
        />,
        { wrapper: SpanForm },
      );
      const input = c.getByDisplayValue("1s 500ms");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "5min" } });
      expect(c.getByText("Timeout must be 1min or less")).toBeTruthy();
    });

    it("should take a crude unit and crude bounds", () => {
      const millisecond = Number(TimeSpan.MILLISECOND.valueOf());
      const c = render(
        <Form.TimeSpanField
          path={span.timeoutMs}
          label="Timeout"
          unit={millisecond}
          bounds={{ lower: 100 * millisecond, upper: 60_000 * millisecond }}
        />,
        { wrapper: SpanForm },
      );
      const input = c.getByDisplayValue("1s 500ms");
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: "5min" } });
      expect(c.getByText("Timeout must be 1min or less")).toBeTruthy();
      fireEvent.change(input, { target: { value: "50" } });
      expect(c.getByText("Timeout must be 100ms or more")).toBeTruthy();
      edit(input, "250");
      expect(c.getByDisplayValue("250ms")).toBeTruthy();
    });

    it("should store undefined when an emptiable field is emptied", () => {
      const c = render(
        <Form.TimeSpanField
          path={span.keepAlive}
          unit={TimeSpan.SECOND}
          emptiable
          inputProps={{ placeholder: "30s" }}
        />,
        { wrapper: SpanForm },
      );
      edit(c.getByDisplayValue("30s"), "");
      expect(c.getByPlaceholderText("30s")).toHaveProperty("value", "");
    });
  });
});
