// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { memo, type ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Form } from "@/form";
import { Input } from "@/input";
import type { Status } from "@/status";

const schema = z.object({
  lines: z.array(
    z.object({ key: z.string(), port: z.number(), line: z.number(), note: z.string() }),
  ),
});
const path = deep.path<z.infer<typeof schema>>();

const LINES = [
  { key: "a", port: 0, line: 1, note: "" },
  { key: "b", port: 0, line: 2, note: "" },
  { key: "c", port: 1, line: 3, note: "" },
];

let form: Form.UseReturn<typeof schema>;

const renders = new Map<string, number>();

interface RowProps {
  rowKey: string;
}

// Memoized, as an item of a list is.
const Row = memo(({ rowKey }: RowProps): ReactElement => {
  const field = Form.useField(path.lines[rowKey].line);
  const messageID = Form.useRowMessageID(path.lines[rowKey].line);
  renders.set(rowKey, (renders.get(rowKey) ?? 0) + 1);
  return (
    <Input.Item
      showLabel={false}
      showHelpText={false}
      status={field.status.variant}
      helpText={field.status.message}
      messageID={messageID}
    >
      <Input.Numeric
        value={field.value}
        onChange={field.onChange}
        aria-label={`Line ${rowKey}`}
      />
    </Input.Item>
  );
});
Row.displayName = "Row";

interface HarnessProps {
  /** The keys of the rows in view. */
  mounted: string[];
  statuses?: Status.Crude[];
  detailed?: string;
}

const Harness = ({ mounted, statuses, detailed }: HarnessProps): ReactElement => {
  form = Form.use({ schema, values: { lines: LINES } });
  return (
    <Form.Form<typeof schema> {...form}>
      <Form.Rows
        path={path.lines}
        rowName={({ port, line }, i) =>
          line === 0 ? `Row ${i + 1}` : `port${port}/line${line}`
        }
        fields={{ port: "", line: "", device: "device" }}
        statuses={statuses}
        detailed={detailed}
      >
        {mounted.map((key) => (
          <Row key={key} rowKey={key} />
        ))}
        <Form.RowErrorLine />
      </Form.Rows>
    </Form.Form>
  );
};

const fail = (target: deep.Target<unknown>, message: string): void =>
  act(() => form.setStatus(target, { variant: "error", message }));

describe("Form.Rows", () => {
  it("should name the row of an error and describe its field by the line", () => {
    render(<Harness mounted={["a", "b"]} />);
    fail(path.lines.b.line, "Taken");
    const text = screen.getByText("port0/line2: Taken");
    const field = screen.getByLabelText("Line b");
    expect(field.getAttribute("aria-invalid")).toBe("true");
    expect(field.getAttribute("aria-describedby")).toBe(text.id);
    expect(screen.getByLabelText("Line a").hasAttribute("aria-describedby")).toBe(
      false,
    );
  });

  it("should give the name of a row its position", () => {
    render(<Harness mounted={["b"]} />);
    act(() => form.set(path.lines.b.line, 0));
    fail(path.lines.b.line, "Required");
    expect(screen.getByText("Row 2: Required")).toBeTruthy();
  });

  it("should show the first error in the order of the rows", () => {
    render(<Harness mounted={["a", "b", "c"]} />);
    fail(path.lines.c.line, "Late");
    fail(path.lines.a.line, "Early");
    const text = screen.getByText("port0/line1: Early");
    expect(text.parentElement?.textContent).toContain("(1 more error)");
  });

  it("should show the error of a row that is out of view", () => {
    render(<Harness mounted={["a"]} />);
    fail(path.lines.c.line, "Taken");
    expect(screen.getByText("port1/line3: Taken")).toBeTruthy();
  });

  it("should leave out a field that the rows do not show", () => {
    render(<Harness mounted={["a"]} />);
    fail(path.lines.a.note, "Too long");
    expect(screen.queryByText(/Too long/)).toBeNull();
  });

  it("should show a given status until the form has one for the field", () => {
    const key = String(path.lines.a.line);
    render(
      <Harness
        mounted={["a"]}
        statuses={[{ key, variant: "error", message: "Failed read" }]}
      />,
    );
    expect(screen.getByText("port0/line1: Failed read")).toBeTruthy();
    fail(path.lines.a.line, "Taken");
    expect(screen.getByText("port0/line1: Taken")).toBeTruthy();
    expect(screen.queryByText(/Failed read/)).toBeNull();
  });

  it("should leave out the errors of the detailed row, and still describe its field", () => {
    const { rerender } = render(<Harness mounted={["a", "b"]} detailed="a" />);
    fail(path.lines.a.line, "Early");
    expect(screen.queryByText(/Early/, { ignore: "[hidden]" })).toBeNull();
    const field = screen.getByLabelText("Line a");
    const id = field.getAttribute("aria-describedby") ?? "";
    expect(document.getElementById(id)?.textContent).toBe("Early");
    fail(path.lines.b.line, "Late");
    expect(screen.getByText("port0/line2: Late")).toBeTruthy();
    expect(screen.queryByText(/more error/)).toBeNull();
    rerender(<Harness mounted={["a", "b"]} detailed="b" />);
    expect(screen.getByText("port0/line1: Early")).toBeTruthy();
    expect(screen.queryByText(/Late/, { ignore: "[hidden]" })).toBeNull();
  });

  it("should clear the line when the field changes", () => {
    render(<Harness mounted={["a"]} />);
    fail(path.lines.a.line, "Taken");
    const field = screen.getByLabelText("Line a");
    fireEvent.change(field, { target: { value: "7" } });
    fireEvent.blur(field);
    expect(screen.queryByText(/Taken/)).toBeNull();
  });

  it("should render only the edited row on an edit", () => {
    render(<Harness mounted={["a", "b"]} />);
    const before = renders.get("b");
    act(() => form.set(path.lines.a.line, 7));
    expect(renders.get("a")).toBeGreaterThan(1);
    expect(renders.get("b")).toBe(before);
  });

  it("should throw when a line has no rows around it", () => {
    expect(() => render(<Form.RowErrorLine />)).toThrow("within Form.Rows");
  });
});
