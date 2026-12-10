// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import {
  READ_SCHEMAS,
  READ_TYPE,
  type ReadSchemas,
  WRITE_SCHEMAS,
  WRITE_TYPE,
  type WriteSchemas,
} from "@/feature/http/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

export const DEFAULT_READ_NAME = "HTTP read task";
export const DEFAULT_WRITE_NAME = "HTTP write task";

const retrieveOnlyServer = async (client: Synnax): Promise<string | undefined> => {
  const servers = await client.http.servers.retrieve({ limit: 2 });
  return servers.length === 1 ? servers[0].key : undefined;
};

const getReadInitialValues: Task.GetInitialValues<ReadSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = READ_SCHEMAS.config.parse(config ?? {});
  if (deviceKey != null) cfg.device = deviceKey;
  else if (config == null) cfg.device = await retrieveOnlyServer(client);
  return { name: DEFAULT_READ_NAME, type: READ_TYPE, config: cfg };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues: getReadInitialValues,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: "HTTP read task",
  label: "Read",
  icon: <Icon.Logo.HTTP />,
  useOnSelect: useCreateRead,
};

const getWriteInitialValues: Task.GetInitialValues<WriteSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = WRITE_SCHEMAS.config.parse(config ?? {});
  if (deviceKey != null) cfg.device = deviceKey;
  else if (config == null) cfg.device = await retrieveOnlyServer(client);
  return { name: DEFAULT_WRITE_NAME, type: WRITE_TYPE, config: cfg };
};

export const useCreateWrite = Task.createUseCreate({
  getInitialValues: getWriteInitialValues,
});

export const WriteSelectable: Selector.Selectable = {
  type: WRITE_TYPE,
  title: "HTTP write task",
  label: "Write",
  icon: <Icon.Logo.HTTP />,
  useOnSelect: useCreateWrite,
};
