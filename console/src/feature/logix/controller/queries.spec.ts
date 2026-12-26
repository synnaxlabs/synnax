// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import { createController, createRack } from "@/feature/logix/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Logix controller queries", () => {
  it("should rename a controller", async () => {
    const { key } = await createController(client);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Logix.Controller.useRename(), { wrapper });
    const name = uniqueName("renamed");
    await act(async () => {
      await result.current.updateAsync({ key, name });
    });
    expect((await client.logix.controllers.retrieve({ key })).name).toBe(name);
  });

  it("should delete a controller", async () => {
    const { key } = await createController(client);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Logix.Controller.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(key);
    });
    expect(
      await client.logix.controllers.retrieve({ where: { key: { eq: key } } }),
    ).toEqual([]);
  });

  describe("useForm", () => {
    const { formPath, ZERO_FORM_VALUES } = Logix.Controller;

    it("should keep one key across a retried create", async () => {
      const rack = await createRack(client);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("controller");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          Logix.Controller.useForm({
            query: null,
            initialValues: {
              ...ZERO_FORM_VALUES,
              name,
              rack: missingRack,
              address: { host: "10.0.0.7" },
            },
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.logix.controllers.retrieve({
        where: { name: { eq: name } },
      });
      expect(stored.map((c) => c.key)).toEqual([key]);
    });

    it("should update a controller whose create committed before a lost reply", async () => {
      const controller = await createController(client, { path: "1,4" });
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          Logix.Controller.useForm({
            query: null,
            initialValues: Logix.Controller.formSchema.parse({ ...controller, name }),
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(
        await client.logix.controllers.retrieve({ key: controller.key }),
      ).toMatchObject({ name, address: controller.address, path: "1,4" });
    });
  });
});
