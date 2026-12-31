// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tls } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { deep, uuid } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";
import * as z from "zod";

import { selectFromDropdown } from "@/platform/task/testutil";
import { TLS } from "@/platform/tls";
import {
  createConsoleWrapper,
  findDialogTriggerByText,
  getInputItem,
  renderWithConsole,
} from "@/testutil";

const schema = z.object({ transport: tls.transportZ });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  value: tls.Transport;
  onChange: (values: Values) => void;
  mode?: Form.Mode;
}

const Fixture = ({ value, onChange, mode }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { transport: value },
    mode,
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <TLS.EncryptionField path={path.transport} rack={0} name="Broker" />
      <button onClick={() => form.validate()}>Save</button>
    </Form.Form>
  );
};

const renderField = async (
  value: tls.Transport,
): Promise<Mock<(v: Values) => void>> => {
  const onChange = vi.fn<(v: Values) => void>();
  await renderWithConsole(<Fixture value={value} onChange={onChange} />);
  return onChange;
};

const lastValues = (onChange: Mock<(v: Values) => void>): Values => {
  const { calls } = onChange.mock;
  if (calls.length === 0) throw new Error("the form never changed");
  return calls[calls.length - 1][0];
};

const SYSTEM_ROOTS: tls.Transport = {
  type: "tls",
  serverTrust: { type: "system_roots" },
};

describe("TLS.EncryptionField", () => {
  it("should trust the system roots when it turns TLS on", async () => {
    const onChange = await renderField({ type: "plaintext" });
    expect(screen.queryByText("Trust", { selector: "label" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "TLS" }));
    await waitFor(() => expect(lastValues(onChange).transport).toEqual(SYSTEM_ROOTS));
    expect(await screen.findByText("Trust", { selector: "label" })).toBeTruthy();
  });

  it("should drop the certificates when it turns TLS off", async () => {
    const onChange = await renderField({ ...SYSTEM_ROOTS, clientCertificate: "key" });
    fireEvent.click(screen.getByRole("button", { name: "None" }));
    await waitFor(() =>
      expect(lastValues(onChange).transport).toEqual({ type: "plaintext" }),
    );
    expect(screen.queryByText("Client certificate", { selector: "label" })).toBeNull();
  });

  it("should ask for an authority only while the trust names one", async () => {
    const onChange = await renderField(SYSTEM_ROOTS);
    expect(
      screen.queryByText("Certificate authority", { selector: "label" }),
    ).toBeNull();
    await selectFromDropdown("System roots", "Certificate authority");
    await waitFor(() =>
      expect(lastValues(onChange).transport).toEqual({
        type: "tls",
        serverTrust: { type: "certificate_authority", certificate: "" },
      }),
    );
    expect(schema.safeParse(lastValues(onChange)).success).toBe(false);
    await selectFromDropdown("Certificate authority", "System roots");
    await waitFor(() => expect(lastValues(onChange).transport).toEqual(SYSTEM_ROOTS));
    expect(schema.safeParse(lastValues(onChange)).success).toBe(true);
  });

  it("should warn when the connection accepts any server", async () => {
    await renderField(SYSTEM_ROOTS);
    await selectFromDropdown("System roots", "Any server");
    expect(await screen.findByText(/accepts any server/)).toBeTruthy();
  });

  it("should show an error of the client certificate on its field", async () => {
    await renderField({ ...SYSTEM_ROOTS, clientCertificate: "key" });
    fireEvent.click(screen.getByText("Save"));
    const field = getInputItem("Client certificate");
    expect(
      await within(field).findByText("Client certificate is not valid"),
    ).toBeTruthy();
  });

  it("should leave a cleared client certificate out of the values", async () => {
    const onChange = vi.fn<(v: Values) => void>();
    const { wrapper } = await createConsoleWrapper({ client: createTestClient() });
    const value = { ...SYSTEM_ROOTS, clientCertificate: uuid.create() };
    render(<Fixture value={value} onChange={onChange} />, { wrapper });
    fireEvent.keyDown(await findDialogTriggerByText("Certificate not found"), {
      key: "Delete",
    });
    await waitFor(() => expect(lastValues(onChange).transport).toEqual(SYSTEM_ROOTS));
    expect(await screen.findByText("No certificate")).toBeTruthy();
    expect(schema.safeParse(lastValues(onChange)).success).toBe(true);
  });

  it("should keep the client certificate of a form in preview", async () => {
    const onChange = vi.fn<(v: Values) => void>();
    const { wrapper } = await createConsoleWrapper({ client: createTestClient() });
    const value = { ...SYSTEM_ROOTS, clientCertificate: uuid.create() };
    render(<Fixture value={value} onChange={onChange} mode="preview" />, { wrapper });
    fireEvent.keyDown(await screen.findByText("Certificate not found"), {
      key: "Delete",
    });
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByText("Certificate not found")).toBeTruthy();
  });
});
