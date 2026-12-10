// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { calculation } from "@/calculation";
import type { channel } from "@/channel";
import { ExpressionChangedError, NotFoundError } from "@/index";
import { createTestClient } from "@/testutil";

const client = createTestClient();

const createCalculated = async (): Promise<{ ch: channel.Channel; key: string }> => {
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.INT64,
    virtual: true,
    expression: "return 1",
  });
  const key = ch.payload.calculation;
  if (key == null) throw new Error("the Core sent no calculation key");
  return { ch, key };
};

const storedOf = async (ch: channel.Channel): Promise<channel.Channel> =>
  await createTestClient().channels.retrieve(ch.key);

describe("calculation", () => {
  describe("dispatch", () => {
    it("should set the expression with no base", async () => {
      const { ch, key } = await createCalculated();
      await client.calculations.dispatch(
        key,
        calculation.setExpression({ expression: "return 2" }),
      );
      expect((await storedOf(ch)).expression).toEqual("return 2");
    });

    it("should set the expression from a client that never retrieved the calculation", async () => {
      const { ch, key } = await createCalculated();
      await createTestClient().calculations.dispatch(
        key,
        calculation.setExpression({ expression: "return 2" }),
      );
      expect((await storedOf(ch)).expression).toEqual("return 2");
    });

    it("should throw NotFoundError for a calculation that does not exist", async () => {
      await expect(
        client.calculations.dispatch(
          uuid.create(),
          calculation.setExpression({ expression: "return 2" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });

    it("should set the expression from the stored expression", async () => {
      const { ch, key } = await createCalculated();
      await client.calculations.dispatch(
        key,
        calculation.setExpression({ expression: "return 2", base: "return 1" }),
      );
      expect((await storedOf(ch)).expression).toEqual("return 2");
    });

    it("should refuse a base that differs from the stored expression, with the stored expression", async () => {
      const { ch, key } = await createCalculated();
      await client.calculations.dispatch(
        key,
        calculation.setExpression({ expression: "return 2" }),
      );
      const err = await client.calculations
        .dispatch(
          key,
          calculation.setExpression({ expression: "return 3", base: "return 1" }),
        )
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(ExpressionChangedError);
      expect(err).toMatchObject({ key, expression: "return 2" });
      expect((await storedOf(ch)).expression).toEqual("return 2");
    });

    it("should set the expression from a base with setExpression", async () => {
      const { ch, key } = await createCalculated();
      await client.calculations.setExpression(key, "return 2", "return 1");
      expect((await storedOf(ch)).expression).toEqual("return 2");
      await expect(
        client.calculations.setExpression(key, "return 3", "return 1"),
      ).rejects.toThrow(ExpressionChangedError);
      expect((await storedOf(ch)).expression).toEqual("return 2");
    });

    it("should set the operations of the channel", async () => {
      const { ch, key } = await createCalculated();
      const operations: channel.Operation[] = [
        { type: "avg", resetChannel: 0, duration: TimeSpan.seconds(5) },
      ];
      await client.calculations.dispatch(
        key,
        calculation.set({
          path: ["operations"],
          value: calculation.fromChannelOperations(operations),
        }),
      );
      expect((await storedOf(ch)).operations).toEqual(operations);
    });
  });
});
