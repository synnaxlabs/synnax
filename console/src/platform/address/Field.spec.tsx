// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { deep, net } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";
import { z } from "zod";

import { Address } from "@/platform/address";
import { renderWithConsole } from "@/testutil";

const schema = z.object({ address: net.addressZ });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  value: net.Address;
  onChange: (values: Values) => void;
}

const Fixture = ({ value, onChange }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { address: value },
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <Address.Field
        path={path.address}
        defaultPort={8883}
        hostPlaceholder="broker.example.com"
      />
    </Form.Form>
  );
};

const renderField = async (value: net.Address): Promise<Mock<(v: Values) => void>> => {
  const onChange = vi.fn<(v: Values) => void>();
  await renderWithConsole(<Fixture value={value} onChange={onChange} />);
  return onChange;
};

const commit = (input: HTMLElement, value: string): void => {
  fireEvent.change(input, { target: { value } });
  fireEvent.blur(input);
};

describe("Address.Field", () => {
  it("should store a typed port as a number", async () => {
    const onChange = await renderField({ host: "broker" });
    commit(screen.getByPlaceholderText("8883"), "1884");
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith({
        address: { host: "broker", port: 1884 },
      }),
    );
  });

  it("should hold a typed port to the TCP port range", async () => {
    const onChange = await renderField({ host: "broker" });
    commit(screen.getByPlaceholderText("8883"), "70000");
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith({
        address: { host: "broker", port: 65535 },
      }),
    );
  });

  it("should leave the port out when it is emptied", async () => {
    const onChange = await renderField({ host: "broker", port: 1884 });
    commit(screen.getByDisplayValue("1884"), "");
    await waitFor(() => expect(onChange).toHaveBeenCalled());
    const [[values]] = onChange.mock.calls.slice(-1);
    expect(values.address).not.toHaveProperty("port");
    expect(schema.safeParse(values).success).toBe(true);
  });
});
