// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, net } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Form } from "@/form";

const schema = z.object({ broker: net.addressZ });
type Values = z.infer<typeof schema>;
const values = deep.path<Values>();
// A hostname of 254 characters whose labels are each short enough to be valid.
const LONG_HOST = `${`${"a".repeat(63)}.`.repeat(3)}${"a".repeat(62)}`;

describe("Form length check messages", () => {
  it("should show the generated message that names a nested field", () => {
    const { result } = renderHook(() =>
      Form.use<typeof schema>({ schema, values: { broker: { host: "localhost" } } }),
    );
    const form = result.current;
    form.set(values.broker.host, "");
    expect(form.validate()).toBe(false);
    expect(form.get(values.broker.host).status.message).toBe("Host is required");
    form.set(values.broker.host, LONG_HOST);
    expect(form.validate()).toBe(false);
    expect(form.get(values.broker.host).status.message).toBe(
      "Host must be at most 253 characters long",
    );
  });
});
