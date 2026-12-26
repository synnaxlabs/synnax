// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { telem } from "@/telem/aether";
import { renderHook } from "@/testutil";
import { Gauge } from "@/vis/gauge";
import { gauge } from "@/vis/gauge/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const STALE = stalenessTest.createRegistry(gauge.Gauge.TYPE, gauge.Gauge.z);

const TELEM = telem.streamChannelValue({ channel: 0 });

describe("Gauge.use", () => {
  it("should return the staleness the worker reports", async () => {
    const { result } = renderHook(
      () => Gauge.use({ aetherKey: "gauge", box: box.ZERO, telem: TELEM }),
      {
        registry: STALE,
      },
    );
    await waitFor(() => expect(result.current.stale).toBe(true));
  });
});
