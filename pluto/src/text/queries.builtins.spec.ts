// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color as xcolor } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Text } from "@/text";

const client = createTestClient();
const remote = createTestClient();

const RED: color.Ref = { type: "fixed", value: xcolor.construct("#FF0000") };

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    await remote.connect();
  });

  describe("useRestore", () => {
    it("should write the shipped name and look back onto an edited built-in", async () => {
      const shipped = (await client.textStyles.retrieveBuiltins()).at(-1);
      if (shipped == null) throw new Error("the Core ships no text styles");
      const { handle } = await remote.textStyles.retrieve(shipped.key);
      await remote.textStyles.dispatch(shipped.key, [
        text.set({ path: ["name"], value: "Edited" }),
        text.set({ path: ["size"], value: shipped.size + 1 }),
        text.set({ path: ["weight"], value: 900 }),
        text.set({ path: ["color"], value: RED }),
      ]);
      const { result } = renderHook(Text.useRestore, { wrapper });
      await act(async () => {
        await result.current.updateAsync(shipped);
      });
      expect(result.current.variant).toEqual("success");
      expect(await createTestClient().textStyles.retrieve(shipped.key)).toEqual({
        ...shipped,
        handle,
      });
    });
  });
});
