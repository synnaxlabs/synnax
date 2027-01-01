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
import { deep, net } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";
import * as z from "zod";

import { TLS } from "@/platform/tls";
import { renderWithConsole } from "@/testutil";

const schema = z.object({ address: net.addressZ, transport: tls.transportZ });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  transport: tls.Transport;
  onChange: (values: Values) => void;
}

const Fixture = ({ transport, onChange }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { address: { host: "old" }, transport },
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <TLS.AddressField
        path={path.address}
        transport={path.transport}
        ports={{ plaintext: 1883, tls: 8883 }}
        schemes={{ plaintext: "mqtt", tls: "mqtts" }}
      />
    </Form.Form>
  );
};

const renderField = async (
  transport: tls.Transport,
): Promise<Mock<(v: Values) => void>> => {
  const onChange = vi.fn<(v: Values) => void>();
  await renderWithConsole(<Fixture transport={transport} onChange={onChange} />);
  return onChange;
};

const paste = (text: string): void => {
  fireEvent.paste(screen.getByLabelText(/^Host/), {
    clipboardData: { getData: () => text },
  });
};

const PINNED: tls.Transport = {
  type: "tls",
  serverTrust: { type: "certificate_authority", certificate: "stand-3-ca" },
};

describe("TLS.AddressField", () => {
  it("should show the default port of the transport", async () => {
    await renderField({ type: "plaintext" });
    expect(screen.getByLabelText(/^Port/)).toHaveProperty("placeholder", "1883");
    paste("mqtts://broker.local");
    await waitFor(() =>
      expect(screen.getByLabelText(/^Port/)).toHaveProperty("placeholder", "8883"),
    );
  });

  it.each<[string, tls.Transport, string, tls.Transport]>([
    [
      "turn TLS on",
      { type: "plaintext" },
      "mqtts://broker.local",
      { type: "tls", serverTrust: { type: "system_roots" } },
    ],
    ["turn TLS off", PINNED, "mqtt://broker.local", { type: "plaintext" }],
    ["keep the picked certificates", PINNED, "mqtts://broker.local", PINNED],
    ["keep the transport for a bare address", PINNED, "broker.local:8883", PINNED],
  ])("should %s", async (_, before, text, after) => {
    const onChange = await renderField(before);
    paste(text);
    await waitFor(() => {
      const [[values]] = onChange.mock.calls.slice(-1);
      expect(values.address.host).toBe("broker.local");
      expect(values.transport).toEqual(after);
    });
  });
});
