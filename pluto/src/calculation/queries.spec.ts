// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type calculation, DataType, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Calculation } from "@/calculation";
import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

const FAILED = "Failed to compile calculation";

const client = createTestClient();

/** @returns a calculation that reads a new virtual channel, and that channel. */
const createReading = async () => {
  const source = await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT32,
    virtual: true,
  });
  const calc = await client.calculations.create({
    name: id.create(),
    expression: `return ${source.name} * 2`,
  });
  return { calc, source };
};

/**
 * Deletes the input of a calculation, so the Core writes an error status to it, and
 * waits until a client with nothing cached reads the status.
 */
const breakCalculation = async (
  calc: calculation.Calculation,
  source: { key: number },
): Promise<void> => {
  await client.channels.delete(source.key);
  await expect
    .poll(
      async () =>
        (
          await createTestClient().calculations.retrieve({
            key: calc.key,
            includeStatus: true,
          })
        ).status?.message,
      { interval: 200 },
    )
    .toBe(FAILED);
};

const renderStatus = async (key: calculation.Key, c: Synnax = client) =>
  renderHook(() => Calculation.useResultStatus({ key }), {
    wrapper: await createAsyncSynnaxWrapper({ client: c }),
  });

describe("Calculation", () => {
  describe("useResultStatus", () => {
    it("should read the error status of a calculation", async () => {
      const { calc, source } = await createReading();
      await breakCalculation(calc, source);
      const { result } = await renderStatus(calc.key, createTestClient());
      await waitFor(() => {
        expect(result.current.data?.variant).toEqual("error");
        expect(result.current.data?.message).toEqual(FAILED);
        expect(result.current.data?.description).not.toEqual("");
      });
    });

    it("should read no status for a calculation that has none", async () => {
      const { calc } = await createReading();
      const { result } = await renderStatus(calc.key);
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.data).toBeUndefined();
    });

    it("should show a status that the Core writes after the read", async () => {
      const { calc, source } = await createReading();
      const local = createTestClient();
      const { result } = await renderStatus(calc.key, local);
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.data).toBeUndefined();
      await act(async () => {
        await client.channels.delete(source.key);
      });
      await waitFor(() => {
        expect(result.current.data?.variant).toEqual("error");
        expect(result.current.data?.message).toEqual(FAILED);
      });
    });
  });

  describe("Channel.useResultCalculation", () => {
    it("should read the key of the calculation that writes a channel", async () => {
      const { calc, source } = await createReading();
      const { result } = renderHook(
        () => ({
          output: Channel.useResultCalculation({ key: calc.output }),
          source: Channel.useResultCalculation({ key: source.key }),
        }),
        { wrapper: await createAsyncSynnaxWrapper({ client }) },
      );
      await waitFor(() => {
        expect(result.current.output.data).toEqual(calc.key);
        expect(result.current.source.variant).toEqual("success");
      });
      expect(result.current.source.data).toBeUndefined();
    });
  });
});
