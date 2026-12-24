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
import { describe, expect, it } from "vitest";

import { Installation } from "@/installation";
import { createSynnaxWrapper } from "@/testutil";

describe("Installation queries", () => {
  describe("useResult", () => {
    it("should tell a Core that is no service from one that did not answer", async () => {
      const { result } = renderHook(() => Installation.useResult({}), {
        wrapper: createSynnaxWrapper({ client: createTestClient() }),
      });
      expect(result.current.data).toBeUndefined();
      await waitFor(() => expect(result.current.variant).toBe("success"));
      expect(result.current.data).toBeNull();
    });
  });
});
