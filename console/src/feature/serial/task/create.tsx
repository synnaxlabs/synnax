// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Device } from "@/feature/serial/device";
import { READ_SCHEMAS, READ_TYPE, type ReadSchemas } from "@/feature/serial/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

const DEFAULT_READ_NAME = "Serial read task";

const getReadInitialValues: Task.GetInitialValues<ReadSchemas> = ({
  deviceKey,
  config,
}) => {
  const cfg = READ_SCHEMAS.config.parse(config ?? {});
  if (deviceKey != null) cfg.device = deviceKey;
  return { name: DEFAULT_READ_NAME, type: READ_TYPE, config: cfg };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues: getReadInitialValues,
  deviceMake: Device.MAKE,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: DEFAULT_READ_NAME,
  label: "Read",
  icon: <Icon.Serial />,
  useOnSelect: useCreateRead,
};
