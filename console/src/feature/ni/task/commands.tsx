// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import {
  useCreateAnalogRead,
  useCreateAnalogWrite,
  useCreateCounterRead,
  useCreateDigitalRead,
  useCreateDigitalWrite,
} from "@/feature/ni/task/create";
import { Task } from "@/platform/task";

const CreateAnalogReadCommand = Task.createCommand({
  key: "ni_create_analog_read_task",
  name: "Create NI analog read task",
  aliases: ["DAQ", "National Instruments"],
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateAnalogRead,
});

const CreateAnalogWriteCommand = Task.createCommand({
  key: "ni_create_analog_write_task",
  name: "Create NI analog write task",
  aliases: ["DAQ", "National Instruments"],
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateAnalogWrite,
});

const CreateCounterReadCommand = Task.createCommand({
  key: "ni_create_counter_read_task",
  name: "Create NI counter read task",
  aliases: ["DAQ", "National Instruments"],
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateCounterRead,
});

const CreateDigitalWriteCommand = Task.createCommand({
  key: "ni_create_digital_write_task",
  name: "Create NI digital write task",
  aliases: ["DAQ", "National Instruments"],
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateDigitalWrite,
});

const CreateDigitalReadCommand = Task.createCommand({
  key: "ni_create_digital_read_task",
  name: "Create NI digital read task",
  aliases: ["DAQ", "National Instruments"],
  icon: <Icon.Logo.NI />,
  useOnSelect: useCreateDigitalRead,
});

export const COMMANDS = [
  CreateAnalogReadCommand,
  CreateAnalogWriteCommand,
  CreateCounterReadCommand,
  CreateDigitalWriteCommand,
  CreateDigitalReadCommand,
];
