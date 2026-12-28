// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";

import { Controller } from "@/feature/logix/controller";
import { configure } from "@/feature/logix/task/configure";
import { createWriteChannel } from "@/feature/logix/task/create";
import { createForm } from "@/feature/logix/task/Form";
import { WRITES } from "@/feature/logix/task/side";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  type WriteSchemas,
} from "@/feature/logix/task/types";
import { Task } from "@/platform/task";

const Properties = () => <Controller.Select />;

const Form = createForm({
  path: deep.path<Task.Values<WriteSchemas>>().config.channels,
  side: WRITES,
  createChannel: createWriteChannel,
});

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "logix_write",
  onConfigure: async (client, config) => await configure(client, config, WRITES),
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
