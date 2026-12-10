// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";
import * as z from "zod";

import { selectFromDropdown } from "@/platform/task/testutil";
import { TLS } from "@/platform/tls";
import { getSwitchInput, renderWithConsole } from "@/testutil";

const schema = z.object({ tls: tls.tlsZ });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  value: tls.TLS;
  onChange: (values: Values) => void;
}

const Fixture = ({ value, onChange }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { tls: value },
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <TLS.Field path={path.tls} rack={0} name="Broker" />
    </Form.Form>
  );
};

const renderField = async (value: tls.TLS): Promise<Mock<(v: Values) => void>> => {
  const onChange = vi.fn<(v: Values) => void>();
  await renderWithConsole(<Fixture value={value} onChange={onChange} />);
  return onChange;
};

const lastValues = (onChange: Mock<(v: Values) => void>): Values => {
  const { calls } = onChange.mock;
  if (calls.length === 0) throw new Error("the form never changed");
  return calls[calls.length - 1][0];
};

describe("TLS.Field", () => {
  it("should ask for an authority only while the trust names one", async () => {
    const onChange = await renderField({ serverTrust: { type: "system_roots" } });
    expect(
      screen.queryByText("Certificate authority", { selector: "label" }),
    ).toBeNull();
    await selectFromDropdown("System roots", "Certificate authority");
    await waitFor(() =>
      expect(lastValues(onChange).tls.serverTrust).toEqual({
        type: "certificate_authority",
        certificate: "",
      }),
    );
    expect(schema.safeParse(lastValues(onChange)).success).toBe(false);
    await selectFromDropdown("Certificate authority", "System roots");
    await waitFor(() =>
      expect(lastValues(onChange).tls.serverTrust).toEqual({ type: "system_roots" }),
    );
    expect(schema.safeParse(lastValues(onChange)).success).toBe(true);
  });

  it("should warn when the server certificate is not validated", async () => {
    await renderField({ serverTrust: { type: "system_roots" } });
    await selectFromDropdown("System roots", "No validation");
    expect(await screen.findByText(/accepts any server/)).toBeTruthy();
  });

  it("should leave the client certificate out when it is switched off", async () => {
    const onChange = await renderField({ serverTrust: { type: "system_roots" } });
    fireEvent.click(getSwitchInput("Client certificate"));
    await waitFor(() => expect(lastValues(onChange).tls.clientCertificate).toBe(""));
    expect(schema.safeParse(lastValues(onChange)).success).toBe(false);
    fireEvent.click(getSwitchInput("Client certificate"));
    await waitFor(() =>
      expect(lastValues(onChange).tls).not.toHaveProperty("clientCertificate"),
    );
    expect(schema.safeParse(lastValues(onChange)).success).toBe(true);
  });
});
