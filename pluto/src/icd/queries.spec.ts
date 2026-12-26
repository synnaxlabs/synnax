// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, mqtt, NotFoundError, query, task } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeEach, describe, expect, it } from "vitest";

import { ICD } from "@/icd";
import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  renderHookSuspended,
} from "@/testutil";

const client = createTestClient();

const createICD = async (name: string = `icd-${id.create()}`) =>
  await client.icds.create({
    name,
    messages: [{ name: "State", payload: { format: "binary" } }],
  });

describe("ICD queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("use", () => {
    it("should retrieve an ICD by key", async () => {
      const ic = await createICD();
      const { result } = await renderHookSuspended(() => ICD.use({ key: ic.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current?.key).toEqual(ic.key));
      expect(result.current?.messages).toEqual(ic.messages);
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the ICDs with the keys", async () => {
      const [a, b] = await Promise.all([createICD(), createICD()]);
      await expectMultiple(ICD.useMultiple, [a.key, b.key], wrapper);
    });

    it("should update when one of the ICDs is renamed", async () => {
      const [a, b] = await Promise.all([createICD(), createICD()]);
      await expectMultipleRename(
        ICD.useMultiple,
        [a.key, b.key],
        async (key, name) => await client.icds.rename(key, name),
        wrapper,
      );
    });
  });

  describe("useResultList", () => {
    beforeEach(async () => await waitForStreamLive(client.connection));

    it("should list the matched ICDs and the tasks that come to use them", async () => {
      const ic = await client.icds.create({
        name: `icd-${id.create()}`,
        messages: [{ name: "Setpoint", payload: { format: "json", fields: [] } }],
      });
      const { result } = renderHook(
        () =>
          ICD.useResultList({ where: { key: { in: [ic.key] } }, includeUses: true }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.data?.[0]?.uses).toEqual([]));
      const rack = await client.racks.create({ name: `rack-${id.create()}` });
      const t = await rack.createTask({
        name: `Setpoints ${id.create()}`,
        type: "kafka_write",
        config: {
          targets: [
            {
              key: "plant",
              topic: "plant",
              icd: ic.key,
              message: { message: ic.messages[0].key },
            },
          ],
        },
      });
      await waitFor(() =>
        expect(result.current.data?.[0]?.uses).toEqual([task.resourceID(t.key)]),
      );
    });
  });

  describe("useList", () => {
    it("should list ICDs by key", async () => {
      const [a, b] = await Promise.all([createICD(), createICD()]);
      const { result } = renderHook(
        () => ICD.useList({ query: { where: { key: { in: [a.key, b.key] } } } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() =>
        expect([...result.current.data].sort()).toEqual([a.key, b.key].sort()),
      );
    });

    it("should add an ICD created after the list loads", async () => {
      const key = uuid.create();
      const { result } = renderHook(
        () => ICD.useList({ query: { where: { key: { in: [key] } } } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.answered).toBe(true));
      expect(result.current.data).toEqual([]);
      await client.icds.create({ key, name: `icd-${id.create()}` });
      await waitFor(() => expect(result.current.data).toEqual([key]));
    });
  });

  describe("useCreate", () => {
    it("should create an ICD", async () => {
      const key = uuid.create();
      const name = `icd-${id.create()}`;
      const { result } = renderHook(() => ICD.useCreate(), { wrapper });
      await act(async () => {
        expect(await result.current.updateAsync({ key, name })).toBe(true);
      });
      expect((await client.icds.retrieve({ key })).name).toEqual(name);
    });

    it("should number a taken name and cache the stored one", async () => {
      const { name } = await createICD();
      const key = uuid.create();
      const { result } = renderHook(() => ICD.useCreate(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key, name });
      });
      expect(result.current.data?.name).toEqual(`${name} (1)`);
      const cached = client.icds.watch(key).getCached();
      assert(query.isLive(cached));
      expect(cached.name).toEqual(`${name} (1)`);
    });
  });

  describe("useRename", () => {
    it("should rename an ICD", async () => {
      const renamed = `Renamed ${id.create()}`;
      const ic = await createICD();
      const { result } = await renderHookSuspended(
        () => ({
          name: ICD.useName({ key: ic.key }),
          rename: ICD.useRename(),
        }),
        { wrapper },
      );
      await act(async () => {
        await result.current.rename.updateAsync({ key: ic.key, name: renamed });
      });
      await waitFor(() => expect(result.current.name).toEqual(renamed));
      expect((await client.icds.retrieve({ key: ic.key })).name).toEqual(renamed);
    });
  });

  describe("useDelete", () => {
    it("should delete an ICD", async () => {
      const ic = await createICD();
      const { result } = renderHook(() => ICD.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(ic.key);
      });
      await expect(client.icds.retrieve({ key: ic.key })).rejects.toThrow(
        NotFoundError,
      );
    });

    it("should report an error when a task uses the ICD", async () => {
      const message = icd.messageZ.parse({
        key: uuid.create(),
        name: "Command",
        payload: { format: "json", fields: [] },
      });
      const ic = await client.icds.create({
        name: `icd-${id.create()}`,
        messages: [message],
      });
      const target = mqtt.plainWriteTargetZ.parse({
        type: "plain",
        icd: ic.key,
        message: { message: message.key, bindings: [] },
      });
      const used = await client.tasks.create({
        name: `task-${id.create()}`,
        type: "mqtt_write",
        config: mqtt.writeConfigZ.parse({ targets: [target] }),
      });
      const { result } = renderHook(() => ICD.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(ic.key);
      });
      expect(result.current.variant).toEqual("error");
      expect(result.current.status.message).toEqual("Failed to delete ICD");
      expect(result.current.status.description).toEqual(
        `cannot delete icd ${ic.name} because task ${used.name} uses it`,
      );
    });
  });

  describe("useImport", () => {
    it("should replace the messages of an ICD with an import", async () => {
      const ic = await createICD();
      const csv = "message,field,start_bit,bit_length\nEngine,Rpm,0,16";
      const { result } = renderHook(() => ICD.useImport(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: ic.key,
          format: "csv",
          data: new TextEncoder().encode(csv),
        });
      });
      const retrieved = await client.icds.retrieve({ key: ic.key });
      expect(retrieved.messages.map((m) => m.name)).toEqual(["Engine"]);
    });
  });

  describe("useImportNew", () => {
    const importNew = async (name: string, csv: string, stored = name) => {
      const { result } = renderHook(() => ICD.useImportNew(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          name,
          format: "csv",
          data: new TextEncoder().encode(csv),
        });
      });
      const named = (await client.icds.retrieve({})).filter((ic) => ic.name === stored);
      return { status: result.current.status, named };
    };

    it("should create an ICD with the given name from an import", async () => {
      const name = `icd-${id.create()}`;
      const { named } = await importNew(
        name,
        "message,field,start_bit,bit_length\nEngine,Rpm,0,16",
      );
      expect(named.map(({ messages }) => messages.map((m) => m.name))).toEqual([
        ["Engine"],
      ]);
    });

    it("should number the name of an import when it is taken", async () => {
      const { name } = await createICD();
      const { named } = await importNew(
        name,
        "message,field,start_bit,bit_length\nEngine,Rpm,0,16",
        `${name} (1)`,
      );
      expect(named).toHaveLength(1);
    });

    it("should leave no ICD and show the error when the import fails", async () => {
      const { status, named } = await importNew(`icd-${id.create()}`, "color\n");
      expect(status.description).toEqual(
        'row 1: unknown column "color": expected message, id, extended, length, ' +
          "field, start_bit, bit_length, byte_order, kind, scale, offset, units, min, " +
          "or max",
      );
      expect(named).toEqual([]);
    });
  });

  describe("useForm", () => {
    beforeEach(async () => await waitForStreamLive(client.connection));

    const renderForm = async (key: icd.Key) =>
      await renderHookSuspended(() => ICD.useForm({ query: { key } }), { wrapper });

    it("should show the cached ICD", async () => {
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      expect(result.current.form.value()).toEqual({
        name: ic.name,
        messages: ic.messages,
      });
    });

    it("should send an edit to a message as a path action", async () => {
      const ic = await createICD();
      const [state] = ic.messages;
      const { result } = await renderForm(ic.key);
      const send = spyOnSend(client);
      act(() => result.current.form.set(ICD.formPath.messages[state.key].name, "Mode"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(dispatchesTo(send, "/icd/dispatch", ic.key)).not.toHaveLength(0);
      const stored = await createTestClient().icds.retrieve({ key: ic.key });
      expect(stored.messages[0]).toEqual({ ...state, name: "Mode" });
    });

    it("should insert a message", async () => {
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      const status: icd.Message = {
        key: uuid.create(),
        name: "Status",
        payload: { format: "text", delimiter: ",", prefix: "$", fields: [] },
        replies: [],
      };
      act(() =>
        result.current.form.insert(ICD.formPath.messages, status, ic.messages[0].key),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().icds.retrieve({ key: ic.key });
      expect(stored.messages.map(({ name }) => name)).toEqual(["State", "Status"]);
    });

    it("should store an edit that leaves a problem", async () => {
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      act(() =>
        result.current.form.insert(
          ICD.formPath.messages,
          { ...ic.messages[0], key: uuid.create() },
          ic.messages[0].key,
        ),
      );
      await act(async () => expect(await result.current.flush()).toBe(true));
      const stored = await createTestClient().icds.retrieve({ key: ic.key });
      expect(stored.messages.map(({ name }) => name)).toEqual(["State", "State"]);
    });

    it("should hold an empty name without sending it", async () => {
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      act(() => result.current.form.set(ICD.formPath.name, ""));
      await act(async () => expect(await result.current.flush()).toBe(false));
      expect((await createTestClient().icds.retrieve({ key: ic.key })).name).toEqual(
        ic.name,
      );
    });

    it("should show a rename made elsewhere", async () => {
      const renamed = `Renamed ${id.create()}`;
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      await act(async () => await createTestClient().icds.rename(ic.key, renamed));
      await waitFor(() => expect(result.current.form.value().name).toEqual(renamed));
    });

    it("should show an import made elsewhere", async () => {
      const ic = await createICD();
      const { result } = await renderForm(ic.key);
      const csv = "message,field,start_bit,bit_length\nEngine,Rpm,0,16";
      await act(
        async () =>
          await createTestClient().icds.import(
            ic.key,
            new TextEncoder().encode(csv),
            "csv",
          ),
      );
      await waitFor(() =>
        expect(result.current.form.value().messages.map(({ name }) => name)).toEqual([
          "Engine",
        ]),
      );
    });
  });
});
