// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { useCreateRead, useCreateWrite } from "@/feature/logix/task/create";
import { Task } from "@/platform/task";

const CreateReadCommand = Task.createCommand({
  key: "logix_create_read_task",
  name: "Create Allen-Bradley read task",
  aliases: ["PLC", "Rockwell", "Logix"],
  icon: <Icon.Logo.Rockwell />,
  useOnSelect: useCreateRead,
});

const CreateWriteCommand = Task.createCommand({
  key: "logix_create_write_task",
  name: "Create Allen-Bradley write task",
  aliases: ["PLC", "Rockwell", "Logix"],
  icon: <Icon.Logo.Rockwell />,
  useOnSelect: useCreateWrite,
});

export const COMMANDS = [CreateReadCommand, CreateWriteCommand];
