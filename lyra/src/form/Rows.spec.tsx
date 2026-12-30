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
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Form } from "@/form";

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

interface HarnessProps {
  /** The keys of the rows in view. */
  mounted: string[];
}

const Harness = ({ mounted }: HarnessProps): ReactElement => {
  form = Form.use({ schema, values: { lines: LINES } });
  return (
    <Form.Form<typeof schema> {...form}>
      <Form.Rows
        path={path.lines}
        rowName={({ port, line }) => `port${port}/line${line}`}
        fields={{ port: "", line: "", device: "device" }}
      >
        {mounted.map((key) => (
          <div key={key}>
            <Form.NumericField
              path={path.lines[key].line}
              showLabel={false}
              showHelpText={false}
              inputProps={{ "aria-label": `Line ${key}` }}
            />
          </div>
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

  it("should show the first error in the order of the rows", () => {
    render(<Harness mounted={["a", "b", "c"]} />);
    fail(path.lines.c.line, "Late");
    fail(path.lines.a.line, "Early");
    const text = screen.getByText("port0/line1: Early");
    expect(text.parentElement?.textContent).toContain("and 1 more");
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

  it("should clear the line when the field changes", () => {
    render(<Harness mounted={["a"]} />);
    fail(path.lines.a.line, "Taken");
    const field = screen.getByLabelText("Line a");
    fireEvent.change(field, { target: { value: "7" } });
    fireEvent.blur(field);
    expect(screen.queryByText(/Taken/)).toBeNull();
  });

  it("should throw when a line has no rows around it", () => {
    expect(() => render(<Form.RowErrorLine />)).toThrow("within Form.Rows");
  });
});
