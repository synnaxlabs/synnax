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

import { renderHook } from "@/testutil";
import { Scale } from "@/vis/scale";
import { scale } from "@/vis/scale/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const STALE = stalenessTest.createRegistry(scale.Scale.TYPE, scale.Scale.z);

describe("Scale.use", () => {
  it("should return the staleness the worker reports", async () => {
    const { result } = renderHook(
      () => Scale.use({ aetherKey: "scale", box: box.ZERO }),
      {
        registry: STALE,
      },
    );
    await waitFor(() => expect(result.current.stale).toBe(true));
  });
});
