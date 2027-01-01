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
import * as z from "zod";

import { Address } from "@/platform/address";
import { renderWithConsole } from "@/testutil";

const schema = z.object({ address: net.addressZ, path: z.string() });

type Values = z.infer<typeof schema>;

const path = deep.path<Values>();

interface FixtureProps {
  value: net.Address;
  onChange: (values: Values) => void;
  field?: Partial<Address.FieldProps>;
}

const Fixture = ({ value, onChange, field }: FixtureProps): ReactElement => {
  const form = Form.use({
    schema,
    values: { address: value, path: "/stored" },
    onChange: ({ values }) => onChange(values),
  });
  return (
    <Form.Form<typeof schema> {...form}>
      <Address.Field path={path.address} defaultPort={8883} {...field} />
    </Form.Form>
  );
};

const renderField = async (
  value: net.Address,
  field?: Partial<Address.FieldProps>,
): Promise<Mock<(v: Values) => void>> => {
  const onChange = vi.fn<(v: Values) => void>();
  await renderWithConsole(<Fixture value={value} onChange={onChange} field={field} />);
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
        path: "/stored",
      }),
    );
  });

  it("should hold a typed port to the TCP port range", async () => {
    const onChange = await renderField({ host: "broker" });
    commit(screen.getByPlaceholderText("8883"), "70000");
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith({
        address: { host: "broker", port: 65535 },
        path: "/stored",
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

  describe("paste", () => {
    const paste = (text: string): boolean =>
      fireEvent.paste(screen.getByLabelText(/^Host/), {
        clipboardData: { getData: () => text },
      });

    const expectValues = async (
      onChange: Mock<(v: Values) => void>,
      values: Values,
    ): Promise<void> => {
      await waitFor(() => expect(onChange).toHaveBeenLastCalledWith(values));
    };

    it.each([
      ["a host and a port", "plc.local:502", { host: "plc.local", port: 502 }],
      ["an IP address and a port", " 10.0.0.5:502\n", { host: "10.0.0.5", port: 502 }],
      ["an IPv6 address and a port", "[fe80::1]:502", { host: "fe80::1", port: 502 }],
    ])("should split %s", async (_, text, address) => {
      const onChange = await renderField({ host: "old", port: 1 });
      paste(text);
      await expectValues(onChange, { address, path: "/stored" });
    });

    it.each([
      ["a host", "plc.local"],
      ["an IPv6 address", "fe80::1"],
      ["a URL with a scheme that the field does not take", "ftp://plc.local:502"],
      ["a port that is out of range", "plc.local:70000"],
      ["port 0", "plc.local:0"],
      ["other text", "the PLC on stand 3"],
    ])("should leave %s to the host input", async (_, text) => {
      const onChange = await renderField({ host: "old" }, { schemes: ["mqtts"] });
      // A handler that takes the paste cancels the event.
      expect(paste(text)).toBe(true);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should fill the host, the port, and the path from a URL", async () => {
      const onScheme = vi.fn<(scheme: string) => void>();
      const onChange = await renderField(
        { host: "old", port: 1 },
        { schemes: ["ws", "wss"], urlPath: path.path, onScheme },
      );
      paste("wss://stand3.local:9000/telemetry/live");
      await expectValues(onChange, {
        address: { host: "stand3.local", port: 9000 },
        path: "/telemetry/live",
      });
      expect(onScheme).toHaveBeenCalledExactlyOnceWith("wss");
      expect(screen.queryByText(/^Left out/)).toBeNull();
    });

    it("should empty the port and the path that a URL does not name", async () => {
      const onChange = await renderField(
        { host: "old", port: 1 },
        { schemes: ["http"], urlPath: path.path },
      );
      paste("http://stand3.local/");
      await expectValues(onChange, { address: { host: "stand3.local" }, path: "" });
      const [[values]] = onChange.mock.calls.slice(-1);
      expect(values.address).not.toHaveProperty("port");
    });

    it("should say what it left out until the host changes", async () => {
      const onChange = await renderField({ host: "old" }, { schemes: ["rtsp"] });
      paste("rtsp://operator:hunter2@10.0.0.9/stream1?channel=2");
      await expectValues(onChange, { address: { host: "10.0.0.9" }, path: "/stored" });
      screen.getByText("Left out the login, query, and path of the URL.");
      expect(document.body.textContent).not.toContain("hunter2");
      commit(screen.getByLabelText(/^Host/), "10.0.0.10");
      await waitFor(() => expect(screen.queryByText(/^Left out/)).toBeNull());
    });
  });
});
