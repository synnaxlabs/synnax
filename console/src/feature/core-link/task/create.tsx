// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, link, type Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";

import {
  COPY_SCHEMAS,
  COPY_TYPE,
  type CopySchemas,
} from "@/feature/core-link/task/types";
import { CoreLink } from "@/platform/core-link";
import type { Selector } from "@/platform/selector";
import { Task } from "@/platform/task";

const WHOLE_CORE: link.copy.Source[] = [
  { every: 1, aggregation: "decimate", excluded: false },
];

const getCopyInitialValues: Task.GetInitialValues<CopySchemas> = async ({
  client,
  deviceKey,
  config,
}) => {
  const parsed = COPY_SCHEMAS.config.parse(
    config ?? { link: deviceKey, sources: WHOLE_CORE },
  );
  const { name } = await client.links.retrieve({ key: parsed.link });
  return { name: `Copy to ${name}`, type: COPY_TYPE, config: parsed };
};

const useCreateOnLink = Task.createUseCreate({
  getInitialValues: getCopyInitialValues,
});

/** @returns the first link by name that no task copies to, or else the first one. */
const findLink = async (client: Synnax): Promise<link.Key | undefined> => {
  const [links, tasks] = await Promise.all([
    client.links.retrieve({}),
    client.tasks.retrieve({ type: COPY_TYPE, schemas: COPY_SCHEMAS }),
  ]);
  const taken = new Set(tasks.map(({ config }) => config.link));
  const sorted = links.toSorted((a, b) => a.name.localeCompare(b.name));
  return (sorted.find(({ key }) => !taken.has(key)) ?? sorted.at(0))?.key;
};

/** @throws {Error} if the person may not link this Core to another one. */
const ensureCanLink = async (client: Synnax): Promise<void> => {
  const canLink = await client.access.granted.retrieve(
    await client.users.current.retrieve(),
    { objects: link.TYPE_RESOURCE_ID, action: "create" },
  );
  if (!canLink)
    throw new Error(
      "This Core has no link to another one. Ask an Owner to link a Core first.",
    );
};

/**
 * Creates a task that copies this Core to another one. Without a link to one, the user
 * links a Core first, because the task cannot be stored without it.
 */
export const useCreateCopy: Task.UseCreate = (props) => {
  const client = PSynnax.use();
  const create = useCreateOnLink(props);
  const openCreate = CoreLink.useCreateModal();
  const handleError = Status.useErrorHandler();
  return (params = {}) => {
    if (params.deviceKey != null || params.config != null) {
      create(params);
      return;
    }
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      let key: link.Key | null | undefined = await findLink(client);
      if (key == null) {
        await ensureCanLink(client);
        key = await openCreate();
      }
      if (key != null) create({ ...params, deviceKey: key });
    }, "Failed to create task");
  };
};

export const CopySelectable: Selector.Selectable = {
  type: COPY_TYPE,
  title: "Copy to another Core",
  label: "Copy",
  icon: <Icon.Core />,
  useOnSelect: useCreateCopy,
};
