// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, zod } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Form } from "@/form";
import { Input } from "@/input";

const formSchema = z.object({
  name: zod.trimmed(z.string()).min(1, "Name is required"),
  note: z.string(),
});

const path = deep.path<z.infer<typeof formSchema>>();

const OnBlur = (): ReactElement => {
  const { value, onChange } = Form.useField(path.name);
  return (
    <Input.Text
      aria-label="on blur"
      value={value}
      onChange={onChange}
      onlyChangeOnBlur
    />
  );
};

const setup = (name = "") => {
  const onChange = vi.fn();
  let form!: Form.UseReturn<typeof formSchema>;
  const Test = (): ReactElement => {
    form = Form.use({ schema: formSchema, values: { name, note: "" }, onChange });
    return (
      <Form.Form<typeof formSchema> {...form}>
        <Form.TextField path={path.name} inputProps={{ "aria-label": "name" }} />
        <OnBlur />
        <Form.TextField path={path.note} inputProps={{ "aria-label": "note" }} />
      </Form.Form>
    );
  };
  render(<Test />);
  const type = (label: string, value: string) =>
    fireEvent.change(screen.getByLabelText(label), { target: { value } });
  const input = screen.getByLabelText<HTMLInputElement>("name");
  act(() => input.focus());
  return { form: () => form, input, type, onChange };
};

describe("a field that zod.trimmed marks", () => {
  it("should keep each key that the user types and never save a space at an end", () => {
    const { form, input, type, onChange } = setup();
    for (const key of "Hot fire ") type("name", input.value + key);
    expect(input.value).toBe("Hot fire ");
    expect(form().value().name).toBe("Hot fire");
    const saved = onChange.mock.calls.map(([{ values }]) => values.name);
    expect(saved).not.toContain("Hot ");
  });

  it("should show the saved value after the user leaves the field", () => {
    const { input, type } = setup();
    type("name", "  Hot fire\t\u00A0");
    expect(input.value).toBe("  Hot fire\t\u00A0");
    act(() => input.blur());
    expect(input.value).toBe("Hot fire");
  });

  it("should show the saved value of an input that sends its text on blur", () => {
    const { form } = setup("Tank");
    const input = screen.getByLabelText<HTMLInputElement>("on blur");
    act(() => input.focus());
    fireEvent.change(input, { target: { value: "Hot fire " } });
    act(() => screen.getByLabelText("note").focus());
    expect(form().value().name).toBe("Hot fire");
    expect(input.value).toBe("Hot fire");
  });

  it("should show one error for a value of only spaces", () => {
    const { form, type } = setup("Tank");
    type("name", " \t\u00A0");
    expect(form().value().name).toBe("");
    expect(screen.getAllByText("Name is required")).toHaveLength(1);
  });

  it("should show a value that something else sets in place of the typed text", () => {
    const { form, input, type } = setup();
    type("name", "Hot ");
    act(() => form().set(path.name, "Cold"));
    expect(input.value).toBe("Cold");
  });

  it("should not trim a field without the mark", () => {
    const { form, type } = setup("Tank");
    type("note", " a ");
    expect(form().value().note).toBe(" a ");
  });
});
