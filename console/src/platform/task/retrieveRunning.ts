// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax, task } from "@synnaxlabs/client";

/**
 * @returns the keys of the tasks that still run. Call it after a question to the user:
 * a start of a task that stopped in the meantime brings it back.
 */
export const retrieveRunning = async (
  client: Synnax,
  keys: task.Key[],
): Promise<task.Key[]> => {
  const tasks = await client.tasks.retrieve({ where: { key: { in: keys } } });
  const running = tasks.filter(({ status }) => status?.details.running === true);
  return running.map(({ key }) => key);
};
