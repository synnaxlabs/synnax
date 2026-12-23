// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { READ_SCHEMAS, READ_TYPE, type ReadSchemas } from "@/feature/rtsp/task/types";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

// A camera holds its whole connection, so every camera is configured.
const retrieveDevices: Task.CreateUseCreateParams["retrieveDevices"] = async (
  client,
  { rack, limit },
) =>
  (
    await client.rtsp.cameras.retrieve(
      rack == null ? { limit } : { where: { rack: { eq: rack } }, limit },
    )
  ).map(({ key }) => ({ key, configured: true }));

const getInitialValues: Task.GetInitialValues<ReadSchemas> = ({ deviceKey }) => {
  const config = READ_SCHEMAS.config.parse({});
  if (deviceKey != null) config.device = deviceKey;
  return { name: "RTSP read task", type: READ_TYPE, config };
};

export const useCreateRead = Task.createUseCreate({
  getInitialValues,
  retrieveDevices,
});

export const ReadSelectable: Selector.Selectable = {
  type: READ_TYPE,
  title: "RTSP read task",
  label: "Read",
  icon: <Icon.Video />,
  useOnSelect: useCreateRead,
};
