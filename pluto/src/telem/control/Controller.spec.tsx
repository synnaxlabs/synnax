// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { Control } from "@/telem/control";
import { createAsyncSynnaxWrapper } from "@/testutil";

class ControllerStub extends aether.Composite<z.ZodObject<{}, z.core.$loose>> {
  static readonly TYPE = "Controller";
  override schema = z.looseObject({});
}

it("should report that it holds no control when it mounts", async () => {
  const Wrapper = await createAsyncSynnaxWrapper({
    client: null,
    additionalRegistry: { Controller: ControllerStub },
  });
  const onStatusChange = vi.fn();
  render(
    <Wrapper>
      <Control.Controller name="Table" onStatusChange={onStatusChange} />
    </Wrapper>,
  );
  await waitFor(() => expect(onStatusChange).toHaveBeenCalledWith("released"));
});
