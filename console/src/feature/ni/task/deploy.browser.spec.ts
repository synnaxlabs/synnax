// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice } from "@/feature/ni/task/testutil";

const client = createTestClient();

const deploy = async (
  type: string,
  schemas: task.Schemas,
  channel: object,
  ports: number[],
) => {
  const dev = await createNIDevice(client);
  const { key } = await client.tasks.create({
    name: uniqueName("deploy"),
    type,
    config: {
      ...(schemas.config.parse({}) as Record<string, unknown>),
      channels: ports.map((port) => ({
        ...channel,
        key: id.create(),
        device: dev.key,
        port,
      })),
    },
  });
  const form = await NI.Task.FORMS[type].load();
  const { signal } = new AbortController();
  return { key, started: form.deploy({ client, key, signal }) };
};

describe("deploy with the form closed", () => {
  const cases = [
    {
      type: NI.Task.ANALOG_READ_TYPE,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
      channel: NI.Task.createAIChannel(),
      message: "Another channel uses ai0",
    },
    {
      type: NI.Task.ANALOG_WRITE_TYPE,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      channel: NI.Task.createAOChannel(),
      message: "Another channel uses ao0",
    },
    {
      type: NI.Task.COUNTER_READ_TYPE,
      schemas: NI.Task.COUNTER_READ_SCHEMAS,
      channel: NI.Task.createCIChannel(),
      message: "Another channel uses ctr0",
    },
    {
      type: NI.Task.DIGITAL_READ_TYPE,
      schemas: NI.Task.DIGITAL_READ_SCHEMAS,
      channel: NI.Task.createDIChannel(),
      message: "Another channel uses",
    },
    {
      type: NI.Task.DIGITAL_WRITE_TYPE,
      schemas: NI.Task.DIGITAL_WRITE_SCHEMAS,
      channel: NI.Task.createDOChannel(),
      message: "Another channel uses",
    },
  ];

  it.each(cases)(
    "should refuse an $type task with two channels on one port",
    async ({ type, schemas, channel, message }) => {
      const { key, started } = await deploy(type, schemas, channel, [0, 0]);
      await expect(started).rejects.toThrow(message);
      const { config } = await client.tasks.retrieve({ key, schemas });
      expect(JSON.stringify(config)).not.toMatch(/"(cmdChannel|channel)":[1-9]/);
    },
  );

  it.each(cases)(
    "should start an $type task whose ports are free",
    async ({ type, schemas, channel }) => {
      const { started } = await deploy(type, schemas, channel, [0, 1]);
      expect(await started).toBe(true);
    },
  );
});
