// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { secret } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Secret } from "@/platform/secret";
import { createSecret } from "@/platform/secret/testutil";
import {
  createConsoleWrapper,
  findDialogTriggerByText,
  getInputBounds,
} from "@/testutil";

const client = createTestClient();

const created: secret.Key[] = [];

afterEach(async () => {
  cleanup();
  for (const key of created.splice(0)) await client.secrets.delete(key);
});

const schema = z.object({ username: z.string(), password: z.string().optional() });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  password: secret.Key;
  allowNone?: boolean;
  mode?: Form.Mode;
}

const Fixture = ({ password, allowNone, mode }: FixtureProps): ReactElement => {
  const values = { username: "operator", password };
  const form = Form.use({ schema, values, mode });
  return (
    <div style={{ width: "140rem" }}>
      <Form.Form<typeof schema> {...form}>
        <Form.Sections>
          <Form.Section title="Security">
            <Secret.LoginField
              username={path.username}
              password={path.password}
              name="Line 2"
              rack={0}
              allowNone={allowNone}
            />
          </Form.Section>
        </Form.Sections>
      </Form.Form>
    </div>
  );
};

describe("Secret.LoginField", () => {
  it("keeps the username and the password equally wide for a long secret name", async () => {
    const { key, name } = await createSecret(
      client,
      created,
      uniqueName("Plant floor broker password ".repeat(4)),
    );
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture password={key} />, { wrapper });
    const password = (await findDialogTriggerByText(name)).getBoundingClientRect();
    const username = getInputBounds(screen.getByLabelText(/^Username/));
    expect(password.top).toBeCloseTo(username.top, 0);
    expect(password.width).toBeCloseTo(username.width, 0);
  });

  it("removes a cleared password that the login may leave out", async () => {
    const { key, name } = await createSecret(client, created);
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture password={key} allowNone />, { wrapper });
    const trigger = await findDialogTriggerByText(name);
    fireEvent.keyDown(trigger, { key: "Delete" });
    expect(await within(trigger).findByText("No secret")).toBeTruthy();
  });

  it("keeps the password of a form in preview", async () => {
    const { key, name } = await createSecret(client, created);
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Fixture password={key} allowNone mode="preview" />, { wrapper });
    fireEvent.keyDown(await screen.findByText(name), { key: "Delete" });
    expect(screen.getByText(name)).toBeTruthy();
  });
});

const PASSWORD_PROPS = { type: "password" } as const;

interface RowFixtureProps {
  onChange: (values: Values) => void;
}

const RowFixture = ({ onChange }: RowFixtureProps): ReactElement => {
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
RowFixture.displayName = "RowFixture";

const renderRow = async () => {
  const onChange = vi.fn<(values: Values) => void>();
  const { wrapper } = await createConsoleWrapper({ client: null });
  render(<RowFixture onChange={onChange} />, { wrapper });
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
