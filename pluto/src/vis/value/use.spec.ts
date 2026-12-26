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
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

const STALE = stalenessTest.createRegistry(value.Value.TYPE, value.Value.z);

const TELEM = telem.streamChannelValue({ channel: 0 });

describe("Value.use", () => {
  it("should return the staleness the worker reports", async () => {
    const { result } = renderHook(
      () => Value.use({ aetherKey: "value", box: box.ZERO, telem: TELEM }),
      {
        registry: STALE,
      },
    );
    await waitFor(() => expect(result.current.stale).toBe(true));
  });
});
