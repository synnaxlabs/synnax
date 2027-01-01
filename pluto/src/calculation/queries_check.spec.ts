// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  calculation,
  channel,
  framer,
  NotFoundError,
  type Synnax,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  newVirtualChannel,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { DataType, id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Calculation } from "@/calculation";
import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const root = createTestClient();

const FRAMER = framer.TYPE_RESOURCE_ID;

const PATH = Channel.calculatedFormPath;

const createCalculation = async (expression: string) =>
  await root.calculations.create({ name: id.create(), expression });

const setStatus = async (key: calculation.Key, description: string) =>
  await root.statuses.set({
    name: "calc",
    variant: "error",
    message: "Failed to compute",
    description,
    time: TimeStamp.now(),
    owner: calculation.resourceID(key),
  });

/** The hooks that the channel tree reads for an item. */
const useTreeItem = (key: channel.Key) => {
  const { data: calc } = Channel.useResultCalculation({ key });
  const { data: status } = Calculation.useResultStatus(
    calc == null ? null : { key: calc },
  );
  const { data: kind } = Channel.useResultKind({ key });
  return { calc, status, icon: kind?.icon };
};

const live = async (client: Synnax) => {
  await waitForStreamLive(client.connection);
  return await createAsyncSynnaxWrapper({ client });
};

describe("Check: calculation queries", () => {
  describe("tree item", () => {
    it("should show a status whose description alone changes", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.handle} * 2`);
      const wrapper = await live(createTestClient());
      const { result } = renderHook(() => useTreeItem(calc.output), { wrapper });
      await waitFor(() => expect(result.current.calc).toEqual(calc.key));
      expect(result.current.icon).toBe(Icon.Calculation);
      await setStatus(calc.key, "first");
      await waitFor(() => expect(result.current.status?.description).toEqual("first"));
      expect(result.current.status?.message).toEqual("Failed to compute");
      await setStatus(calc.key, "second");
      await waitFor(() => expect(result.current.status?.description).toEqual("second"));
    });

    it("should show the icon and no status to a reader without it", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.handle} * 2`);
      await setStatus(calc.key, "hidden");
      const reader = await createTestClientWithPolicy(root, {
        name: "check",
        objects: [channel.TYPE_RESOURCE_ID, FRAMER],
        actions: ["retrieve"],
      });
      const wrapper = await live(reader);
      const { result } = renderHook(() => useTreeItem(calc.output), { wrapper });
      await waitFor(() => expect(result.current.icon).toBe(Icon.Calculation));
      expect(result.current.calc).toBeUndefined();
      expect(result.current.status).toBeUndefined();
    });
  });

  describe("calculated form", () => {
    it("should show an expression that another client saves", async () => {
      const src = await newVirtualChannel(root);
      const calc = await createCalculation(`return ${src.handle} * 2`);
      const wrapper = await live(createTestClient());
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.form.get(PATH.expression).value).toEqual(calc.expression),
      );
      const next = `return ${src.handle} * 3`;
      await root.calculations.setExpression(calc.key, next);
      await waitFor(() =>
        expect(result.current.form.get(PATH.expression).value).toEqual(next),
      );
      expect(result.current.form.get(PATH.calculation).value).toEqual(calc.key);
    });

    it("should keep the values when the Core refuses a create", async () => {
      const client = createTestClient();
      const wrapper = await live(client);
      const name = id.create();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      await waitFor(() => expect(result.current).not.toBeNull());
      act(() => {
        result.current.form.set(PATH.name, name);
        result.current.form.set(PATH.expression, "return nope");
      });
      let saved = true;
      await act(async () => {
        saved = await result.current.saveAsync();
      });
      expect(saved).toBe(false);
      expect(result.current.variant).toEqual("error");
      expect(result.current.form.get(PATH.key).value).toEqual(0);
      expect(result.current.form.get(PATH.calculation).value).toBeUndefined();
      expect(result.current.form.get(PATH.expression).value).toEqual("return nope");
      await expect(root.channels.retrieve(name)).rejects.toSatisfy(
        NotFoundError.matches,
      );
    });

    describe("over several operations", () => {
      const WINDOW = { duration: TimeSpan.seconds(5) };

      /** Opens the form of a new calculation that has operations. */
      const openForm = async (operations: calculation.Operation[]) => {
        const src = await newVirtualChannel(root);
        const reset = await root.channels.create({
          name: id.create(),
          dataType: DataType.BOOLEAN,
          virtual: true,
        });
        const calc = await root.calculations.create({
          name: id.create(),
          expression: `return ${src.handle} * 2`,
          operations: operations.map((op) =>
            op.type === "min" ? { ...op, reset: reset.key } : op,
          ),
        });
        const wrapper = await live(createTestClient());
        const { result } = await renderHookSuspended(
          () => Channel.useCalculatedForm({ query: { key: calc.output } }),
          { wrapper },
        );
        await waitFor(() =>
          expect(result.current.form.get(PATH.calculation).value).toEqual(calc.key),
        );
        const save = async () => {
          let saved = false;
          await act(async () => {
            saved = await result.current.saveAsync();
          });
          expect(saved).toBe(true);
        };
        // The save is not in the cache of root until its change stream delivers it.
        const stored = async () =>
          await createTestClient().calculations.retrieve({ key: calc.key });
        return { calc, reset: reset.key, result, save, src, stored };
      };

      it("should keep each operation when the expression alone changes", async () => {
        const { reset, result, save, src, stored } = await openForm([
          { type: "min", ...WINDOW },
          { type: "derivative" },
          { type: "avg", ...WINDOW },
        ]);
        expect(result.current.form.get(PATH.operations).value).toHaveLength(3);
        act(() => result.current.form.set(PATH.expression, `return ${src.handle} * 4`));
        await save();
        const { expression, operations } = await stored();
        const [min, derivative, avg] = operations;
        expect(min).toEqual({ type: "min", ...WINDOW, reset });
        expect(derivative).toEqual({ type: "derivative" });
        expect(avg).toEqual({ type: "avg", ...WINDOW });
        expect(expression).toEqual(`return ${src.handle} * 4`);
      });

      it("should keep the other operations when the first changes", async () => {
        const { reset, result, save, stored } = await openForm([
          { type: "min", ...WINDOW },
          { type: "derivative" },
          { type: "avg", ...WINDOW },
        ]);
        act(() => result.current.form.set(PATH.operations[0].type, "max"));
        await save();
        expect((await stored()).operations).toEqual([
          { type: "max", ...WINDOW, reset },
          { type: "derivative" },
          { type: "avg", ...WINDOW },
        ]);
      });

      it("should keep the operation behind one that a save took out", async () => {
        const { result, save, stored } = await openForm([
          { type: "avg", ...WINDOW },
          { type: "derivative" },
        ]);
        act(() => result.current.form.set(PATH.operations[0].type, "none"));
        await save();
        expect((await stored()).operations).toEqual([{ type: "derivative" }]);
        // The form stays open when the rename that follows the save fails. A form with
        // no operation here hides the derivative, and the next type that the user picks
        // replaces it.
        await waitFor(() =>
          expect(
            result.current.form
              .get(PATH.operations)
              .value.filter(({ type }) => type !== "none")
              .map(({ type }) => type),
          ).toEqual(["derivative"]),
        );
      });

      it("should keep the operations after the Core refuses a save", async () => {
        const { result, save, src, stored } = await openForm([
          { type: "avg", ...WINDOW },
          { type: "derivative" },
        ]);
        act(() => {
          result.current.form.set(PATH.operations[0].type, "none");
          result.current.form.set(PATH.expression, "return nope");
        });
        await act(async () => {
          expect(await result.current.saveAsync()).toBe(false);
        });
        expect((await stored()).operations).toEqual([
          { type: "avg", ...WINDOW },
          { type: "derivative" },
        ]);
        expect(
          result.current.form.get(PATH.operations).value.map(({ type }) => type),
        ).toEqual(["none", "derivative"]);
        const next = `return ${src.handle} * 4`;
        act(() => result.current.form.set(PATH.expression, next));
        await save();
        const { expression, operations } = await stored();
        expect(operations).toEqual([{ type: "derivative" }]);
        expect(expression).toEqual(next);
      });

      it("should show the operations that another client saves", async () => {
        const { calc, result, save, src, stored } = await openForm([
          { type: "avg", ...WINDOW },
          { type: "derivative" },
        ]);
        act(() => result.current.form.set(PATH.expression, `return ${src.handle} * 4`));
        const next: calculation.Operation[] = [
          { type: "derivative" },
          { type: "max", ...WINDOW },
          { type: "derivative" },
        ];
        await root.calculations.dispatch(
          calc.key,
          calculation.set({ path: ["operations"], value: next }),
        );
        await waitFor(() =>
          expect(
            result.current.form.get(PATH.operations).value.map(({ type }) => type),
          ).toEqual(["derivative", "max", "derivative"]),
        );
        await save();
        expect((await stored()).operations).toEqual(next);
      });
    });
  });
});
