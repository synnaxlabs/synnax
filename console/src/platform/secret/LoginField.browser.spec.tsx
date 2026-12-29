// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Secret } from "@/platform/secret";
import { createConsoleWrapper } from "@/testutil";

const schema = z.object({ username: z.string(), password: z.string() });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

const PASSWORD_PROPS = { type: "password" } as const;

interface FixtureProps {
  onChange: (values: Values) => void;
}

const Fixture = ({ onChange }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { username: "", password: "" },
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <Form.Sections>
        <Form.Section title="Login">
          <Secret.LoginRow username={path.username}>
            <Form.TextField
              path={path.password}
              padHelpText={false}
              inputProps={PASSWORD_PROPS}
            />
          </Secret.LoginRow>
        </Form.Section>
      </Form.Sections>
    </Form.Form>
  );
};
Fixture.displayName = "Fixture";

const renderRow = async () => {
  const onChange = vi.fn<(values: Values) => void>();
  const { wrapper } = await createConsoleWrapper({ client: createTestClient() });
  render(<Fixture onChange={onChange} />, { wrapper });
  const username = await screen.findByRole("textbox", { name: "Username" });
  const password = document.querySelector<HTMLInputElement>("input[type=password]");
  if (password == null) throw new Error("the password has no field");
  return { onChange, username, password };
};

describe("Secret.LoginRow", () => {
  it("should draw the username and its password equally wide on one line", async () => {
    const { username, password } = await renderRow();
    const left = username.getBoundingClientRect();
    const right = password.getBoundingClientRect();
    expect(right.top).toBeCloseTo(left.top, 0);
    expect(right.width).toBeCloseTo(left.width, 0);
    expect(right.left).toBeGreaterThan(left.right);
  });

  it("should set each field on its own", async () => {
    const { onChange, username, password } = await renderRow();
    fireEvent.change(username, { target: { value: "operator" } });
    fireEvent.change(password, { target: { value: "typed" } });
    expect(onChange).toHaveBeenLastCalledWith({
      username: "operator",
      password: "typed",
    });
  });
});
