// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { sift, Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import {
  STREAM_SCHEMAS,
  STREAM_TYPE,
  type StreamSchemas,
} from "@/feature/sift/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

/**
 * @returns the given environment or, with no environment and no config, the only
 * environment if exactly one exists.
 */
const environmentOf = async (
  client: Synnax,
  deviceKey: sift.environment.Key | undefined,
  config: unknown,
): Promise<sift.environment.Key | undefined> => {
  if (deviceKey != null || config != null) return deviceKey;
  const environments = await client.sift.environments.retrieve({ limit: 2 });
  return environments.length === 1 ? environments[0].key : undefined;
};

const getStreamInitialValues: Task.GetInitialValues<StreamSchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const cfg = STREAM_SCHEMAS.config.parse(config ?? {});
  const environment = await environmentOf(client, deviceKey, config);
  if (environment != null) cfg.device = environment;
  return { name: "Sift stream task", type: STREAM_TYPE, config: cfg };
};

export const useCreateStream = Task.createUseCreate({
  getInitialValues: getStreamInitialValues,
});

export const StreamSelectable: Selector.Selectable = {
  type: STREAM_TYPE,
  title: "Sift stream task",
  label: "Stream",
  icon: <Icon.Logo.Sift />,
  useOnSelect: useCreateStream,
};
