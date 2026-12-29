// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";

import { Controller } from "@/feature/logix/controller";
import { configure } from "@/feature/logix/task/configure";
import { createReadChannel } from "@/feature/logix/task/create";
import { createForm } from "@/feature/logix/task/Form";
import { READS } from "@/feature/logix/task/side";
import {
  deployReadConfigZ,
  READ_SCHEMAS,
  type ReadSchemas,
} from "@/feature/logix/task/types";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const CHANNELS = deep.path<Task.Values<ReadSchemas>>().config.channels;

const Properties = () => (
  <>
    <Controller.Select />
    <Flex.Box x grow wrap>
      <Task.Fields.SampleRate />
      <Task.Fields.StreamRate />
      <Task.Fields.NaNFill />
    </Flex.Box>
  </>
);

const Form = createForm({
  path: CHANNELS,
  side: READS,
  createChannel: createReadChannel,
  tareable: true,
  getScaling: ({ scale, raw }) => ({ path: scale, rawPath: raw }),
});

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(CHANNELS)), {
    deploysDevice: true,
  });

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "logix_read",
  onConfigure: async (client, config) => await configure(client, config, READS),
  inputs: ({ channels }) => Task.readInputs(channels),
  useRedeployTooltip,
});
