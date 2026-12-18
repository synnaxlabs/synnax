// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, mqtt, type Synnax as Client, task } from "@synnaxlabs/client";
import { createTestClient, failRequests } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";

export const client = createTestClient();

/** A CSV import that holds one message, Engine, with one field, Rpm. */
export const ENGINE_CSV = "message,field,start_bit,bit_length\nEngine,Rpm,0,16";

/** An XTCE import that holds one message, Housekeeping, with one field, Mode. */
export const SPACECRAFT_XTCE = `<SpaceSystem name="Spacecraft">
  <TelemetryMetaData>
    <ParameterTypeSet>
      <IntegerParameterType name="U8"><IntegerDataEncoding/></IntegerParameterType>
    </ParameterTypeSet>
    <ParameterSet><Parameter name="Mode" parameterTypeRef="U8"/></ParameterSet>
    <ContainerSet>
      <SequenceContainer name="Housekeeping">
        <EntryList><ParameterRefEntry parameterRef="Mode"/></EntryList>
      </SequenceContainer>
    </ContainerSet>
  </TelemetryMetaData>
</SpaceSystem>`;

/** Creates an ICD on the Core with a unique name and the given messages. */
export const createICD = async (
  messages: icd.Message[] = [],
  c: Client = client,
): Promise<icd.ICD> => await c.icds.create({ name: uniqueName("icd"), messages });

/** Creates a write task that sends the message of the ICD. */
export const createWriteTask = async (
  ic: icd.Key,
  message: icd.MessageKey,
): Promise<task.Task> => {
  const target = mqtt.plainWriteTargetZ.parse({
    type: "plain",
    topic: "plant/valve/set",
    icd: ic,
    message: { message, bindings: [] },
  });
  return await client.tasks.create({
    name: uniqueName("task"),
    type: "mqtt_write",
    config: mqtt.writeConfigZ.parse({ targets: [target] }),
  });
};

/**
 * Creates an ICD that holds a Command message and the other messages, and a write task
 * that sends Command.
 */
export const createUsedICD = async (
  others: icd.Message[] = [],
): Promise<{ ic: icd.ICD; used: task.Task }> => {
  const message = icd.messageZ.parse({
    key: uuid.create(),
    name: "Command",
    payload: { format: "json", fields: [] },
  });
  const ic = await createICD([message, ...others]);
  const used = await createWriteTask(ic.key, message.key);
  return { ic, used };
};

/**
 * Fails each lookup by c of the tasks that use an ICD until the test finishes. A frame
 * from another spec makes c fetch the task it names, and that fetch must not fail.
 */
export const failTaskLookup = (c: Client): { failed: () => number } =>
  failRequests(
    c,
    (target, req) =>
      target === "/task/retrieve" &&
      task.retrieveRequestZ.parse(req).where?.icds != null,
    new Error("task lookup failed"),
  );
