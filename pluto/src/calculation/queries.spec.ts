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
    expression: `return ${source.handle} * 2`,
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
  describe("useResultMultiple", () => {
    const renderList = async (outputs: number[] | null, c: Synnax = client) =>
      renderHook(
        () =>
          Calculation.useResultMultiple(
            outputs == null ? null : { where: { output: { in: outputs } } },
          ),
        { wrapper: await createAsyncSynnaxWrapper({ client: c }) },
      );

    it("should read the calculations that write the channels", async () => {
      const [{ calc }, { calc: other }] = await Promise.all([
        createReading(),
        createReading(),
      ]);
      const { result } = await renderList([calc.output]);
      await waitFor(() =>
        expect(result.current.data?.map(({ key }) => key)).toEqual([calc.key]),
      );
      expect(result.current.data?.some(({ key }) => key === other.key)).toBe(false);
    });

    it("should follow the status of a calculation", async () => {
      const { calc, source } = await createReading();
      const { result } = await renderList([calc.output], createTestClient());
      await waitFor(() => expect(result.current.data).toHaveLength(1));
      await act(async () => await breakCalculation(calc, source));
      await waitFor(() =>
        expect(result.current.data?.[0].status?.message).toEqual(FAILED),
      );
    });

    it("should read nothing for a null query", async () => {
      const { result } = await renderList(null);
      expect(result.current.data).toBeUndefined();
      expect(result.current.variant).toEqual("disabled");
    });
  });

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
});
