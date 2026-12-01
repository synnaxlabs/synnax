// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { useCreateRead } from "@/feature/serial/task/create";
import { Command } from "@/platform/command";

const CreateReadCommand = Command.create({
  key: "serial_create_read_task",
  name: "Create serial read task",
  icon: <Icon.Serial />,
  useOnSelect: useCreateRead,
  useVisible: () => Access.useCreateGranted(task.TYPE_RESOURCE_ID),
});

export const COMMANDS = [CreateReadCommand];
