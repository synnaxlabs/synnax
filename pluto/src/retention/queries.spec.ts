// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, type retention } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Retention } from "@/retention";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const createRule = async (): Promise<retention.Rule> => {
  const ch = await client.channels.create({
    name: uniqueName("retained"),
    dataType: DataType.FLOAT32,
  });
  return await client.retentionRules.create({
    target: channel.resourceID(ch.key),
    keep: TimeSpan.days(30),
  });
};

describe("Retention queries", () => {
  describe("useResultList", () => {
    it("should list the rules and follow each change to them", async () => {
      const rule = await createRule();
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Retention.useResultList({}), { wrapper });
      const keepOf = (key: retention.Key): TimeSpan | undefined =>
        result.current.data?.find((r) => r.key === key)?.keep;
      await waitFor(() => expect(keepOf(rule.key)).toEqual(TimeSpan.days(30)));

      const added = await act(createRule);
      onTestFinished(async () => await client.retentionRules.delete(added.key));
      await waitFor(() => expect(keepOf(added.key)).toEqual(TimeSpan.days(30)));

      await act(async () => await client.retentionRules.delete(rule.key));
      await waitFor(() => expect(keepOf(rule.key)).toBeUndefined());
      expect(keepOf(added.key)).toEqual(TimeSpan.days(30));
    });
  });
});
