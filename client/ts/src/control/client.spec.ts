// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { control } from "@/control";
import { NotFoundError } from "@/index";
import { query } from "@/query";
import { createTestClient, TEST_CREDENTIALS, waitForStreamLive } from "@/testutil";
import { user } from "@/user";

const client = createTestClient();

const createVirtual = async () =>
  await client.channels.create({
    name: `control_${id.create()}`,
    dataType: DataType.FLOAT64,
    virtual: true,
  });

const keysOf = (
  states: query.Cached<control.KeyedState[]> | undefined,
): channel.Key[] =>
  query.isLive<control.KeyedState[]>(states) ? states.map(({ key }) => key) : [];

describe("control client", () => {
  describe("retrieve", () => {
    it("should return the state of a channel a writer holds", async () => {
      const ch = await createVirtual();
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { name: "philadelphia" },
      });
      try {
        const state = await client.control.retrieve(ch.key);
        expect(state.key).toEqual(ch.key);
        expect(state.resource).toEqual(ch.key);
        expect(state.subject.name).toEqual("philadelphia");
      } finally {
        await w.close();
      }
    });

    it("should return the key, the source, and the login of a writer", async () => {
      const ch = await createVirtual();
      const source = { type: "schematic", key: uuid.create() };
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { name: "reno", source },
      });
      try {
        const { subject } = await client.control.retrieve(ch.key);
        const u = await client.users.current.retrieve();
        expect(w.subjectKey).not.toEqual("");
        expect(subject).toEqual({
          key: w.subjectKey,
          name: "reno",
          group: 0,
          source,
          owner: user.resourceID(u.key),
        });
      } finally {
        await w.close();
      }
    });

    it("should name a writer whose subject has a source and no name", async () => {
      const ch = await createVirtual();
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { source: { type: "schematic", key: uuid.create() } },
      });
      try {
        const state = await client.control.retrieve(ch.key);
        const u = await client.users.current.retrieve();
        expect(state.subject.name).toEqual(`${u.name} (${TEST_CREDENTIALS.username})`);
      } finally {
        await w.close();
      }
    });

    it("should refuse a writer whose source is no kind of resource", async () => {
      const ch = await createVirtual();
      await expect(
        client.openWriter({
          start: TimeStamp.now(),
          channels: [ch.key],
          controlSubject: { source: { type: "clipboard", key: "1" } },
        }),
      ).rejects.toThrow("invalid type: clipboard");
    });

    it("should name an unnamed writer after the user and username", async () => {
      const ch = await createVirtual();
      const w = await client.openWriter({ start: TimeStamp.now(), channels: [ch.key] });
      try {
        const state = await client.control.retrieve(ch.key);
        const u = await client.users.current.retrieve();
        expect(state.subject.name).toEqual(`${u.name} (${TEST_CREDENTIALS.username})`);
      } finally {
        await w.close();
      }
    });

    it("should return a channel that is held again after a read found it free", async () => {
      const ch = await createVirtual();
      // With no change stream, only a read tells the client of the new holder.
      const reader = createTestClient({ cache: false });
      const holders = async () => {
        const states = await reader.control.store.retrieve([ch.key], { refresh: true });
        return states.map(({ subject }) => subject.name);
      };
      const hold = async (name: string) =>
        await client.openWriter({
          start: TimeStamp.now(),
          channels: [ch.key],
          controlSubject: { name },
        });
      const first = await hold("first");
      expect(await holders()).toEqual(["first"]);
      await first.close();
      expect(await holders()).toEqual([]);
      const second = await hold("second");
      try {
        expect(await holders()).toEqual(["second"]);
      } finally {
        await second.close();
      }
    });

    it("should omit a channel that no subject controls", async () => {
      const ch = await createVirtual();
      expect(await client.control.retrieve([ch.key])).toHaveLength(0);
    });

    it("should throw when a single uncontrolled channel is requested", async () => {
      const ch = await createVirtual();
      await expect(client.control.retrieve(ch.key)).rejects.toThrow(NotFoundError);
    });

    it("should return every controlled channel when no keys are given", async () => {
      const ch = await createVirtual();
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { name: "denver" },
      });
      try {
        const states = await client.control.retrieve({});
        expect(states.some(({ resource }) => resource === ch.key)).toBe(true);
      } finally {
        await w.close();
      }
    });

    it("should return no states when an empty key set is given", async () => {
      const ch = await createVirtual();
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { name: "boulder" },
      });
      try {
        expect(await client.control.retrieve([])).toHaveLength(0);
      } finally {
        await w.close();
      }
    });
  });

  describe("watch", () => {
    it("should deliver a live transfer of a watched key", async () => {
      const ch = await createVirtual();
      const live = client.control.watch([ch.key]);
      const off = live.onChange(() => {});
      try {
        expect(await live.retrieve()).toHaveLength(0);
        await waitForStreamLive(client.connection);
        const w = await client.openWriter({
          start: TimeStamp.now(),
          channels: [ch.key],
          controlSubject: { name: "helena" },
        });
        try {
          await expect.poll(() => keysOf(live.getCached())).toContain(ch.key);
        } finally {
          await w.close();
        }
      } finally {
        off();
      }
    });

    it("should not deliver a live transfer for an empty key set", async () => {
      const ch = await createVirtual();
      const none = client.control.watch([]);
      const witness = client.control.watch([ch.key]);
      const delivered: channel.Key[][] = [];
      const offNone = none.onChange((states) => delivered.push(keysOf(states)));
      const offWitness = witness.onChange(() => {});
      try {
        expect(await none.retrieve()).toHaveLength(0);
        await witness.retrieve();
        await waitForStreamLive(client.connection);
        const w = await client.openWriter({
          start: TimeStamp.now(),
          channels: [ch.key],
          controlSubject: { name: "missoula" },
        });
        try {
          // The witness sees the transfer land in the table, which rechecks every
          // subscribed query in the same batch.
          await expect.poll(() => keysOf(witness.getCached())).toContain(ch.key);
          expect(keysOf(none.getCached())).toEqual([]);
          expect(delivered.flat()).toEqual([]);
        } finally {
          await w.close();
        }
      } finally {
        offNone();
        offWitness();
      }
    });
  });
});
