// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderHook, waitFor } from "@testing-library/react";
import { type PropsWithChildren, Suspense } from "react";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { createTestDevice } from "@/platform/device/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("LabJack.Device.useView", () => {
  it("should read the fields of a generic device", async () => {
    const dev = await createTestDevice(client, {
      name: "Bench T7",
      make: LabJack.Device.MAKE,
      model: LabJack.Device.T7_MODEL,
      properties: { ...LabJack.Device.ZERO_PROPERTIES, identifier: "bench" },
    });
    const Synnax = await createAsyncSynnaxWrapper({ client });
    const wrapper = ({ children }: PropsWithChildren) => (
      <Synnax>
        <Suspense>{children}</Suspense>
      </Synnax>
    );
    const { result } = renderHook(() => LabJack.Device.useView({ key: dev.key }), {
      wrapper,
    });
    await waitFor(() =>
      expect(result.current).toEqual({
        key: dev.key,
        rack: dev.rack,
        name: "Bench T7",
        model: LabJack.Device.T7_MODEL,
        identifier: "bench",
        configured: true,
      }),
    );
  });
});
