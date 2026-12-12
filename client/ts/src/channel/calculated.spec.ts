// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import type { Synnax } from "@/index";
import {
  createTestClient,
  createTestClientWithPolicy,
  waitForStreamLive,
} from "@/testutil";

const admin = createTestClient();

const SUBJECTS: Record<string, () => Promise<Synnax>> = {
  "an admin that never retrieved the calculation": async () => createTestClient(),
  "a reader that cannot read the calculation": async () =>
    await createTestClientWithPolicy(admin, {
      name: id.create(),
      objects: [channel.resourceID(0), framer.resourceID("")],
      actions: ["retrieve"],
    }),
};

const WHERES: Record<string, (prefix: string) => channel.Where> = {
  calculated: (prefix) => ({ calculated: true, name: { startsWith: prefix } }),
  "not virtual or calculated": (prefix) => ({
    or: [{ virtual: false }, { calculated: true }],
    name: { startsWith: prefix },
  }),
};

describe("calculated line", () => {
  Object.entries(SUBJECTS).forEach(([subject, createSubject]) =>
    Object.entries(WHERES).forEach(([line, whereOf]) =>
      it(`should admit and drop an output for ${subject}, ${line}`, async () => {
        const prefix = `calculated_${id.create()}`;
        // The plain virtual channel matches neither where.
        const [, output] = await admin.channels.create([
          { name: `${prefix}_plain`, dataType: DataType.FLOAT32, virtual: true },
          { name: `${prefix}_output`, dataType: DataType.FLOAT32, virtual: true },
        ]);
        const client = await createSubject();
        await client.connect();
        await waitForStreamLive(client.connection);
        const where = whereOf(prefix);
        const list = client.channels.watch({ where });
        const off = list.onChange(() => {});
        const fromCore = async () =>
          (await client.channels.retrieve({ where })).map(({ key }) => key);
        try {
          await list.retrieve();
          const keys = () => (list.getCached()?.records ?? []).map(({ key }) => key);
          expect(keys()).toEqual([]);
          const calc = await admin.calculations.create({
            output: output.key,
            expression: "return 2",
          });
          await expect.poll(keys).toEqual([output.key]);
          expect(await fromCore()).toEqual([output.key]);
          await admin.calculations.delete(calc.key);
          await expect.poll(keys).toEqual([]);
          expect(await fromCore()).toEqual([]);
        } finally {
          off();
        }
      }),
    ),
  );

  it("should keep the outputs of calculations out of a not calculated retrieve", async () => {
    const prefix = `calculated_${id.create()}`;
    const plain = await admin.channels.create({
      name: `${prefix}_plain`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const calc = await admin.calculations.create({
      name: `${prefix}_output`,
      expression: "return 2",
    });
    const { index } = await admin.channels.retrieve(calc.output);
    const name = { startsWith: prefix };
    const keys = async (calculated: boolean) =>
      (await admin.channels.retrieve({ where: { calculated, name } })).map(
        ({ key }) => key,
      );
    expect(await keys(false)).toEqual([plain.key, index]);
    expect(await keys(true)).toEqual([calc.output]);
  });
});
