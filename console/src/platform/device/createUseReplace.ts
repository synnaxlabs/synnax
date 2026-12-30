// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax, task } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import type { verbs } from "@synnaxlabs/x";

import type { ReplaceParams, ReplaceResult } from "@/platform/device/adapter";

const REPLACE: verbs.Verbs = {
  present: "replace",
  past: "replaced",
  participle: "replacing",
};

export interface CreateUseReplaceArgs {
  /** What a device is called in the error, such as "LabJack device". */
  name: string;
  /** Replaces the device in one write in the Core. Returns how its tasks changed. */
  replace: (client: Synnax, params: ReplaceParams) => Promise<task.Refit | void>;
  /** The devices whose tasks have to start again after the replace. */
  affected: (client: Synnax, key: string) => Promise<resource.ID[]> | resource.ID[];
}

/** Creates the hook that gives a device the hardware of another one. */
export const createUseReplace = ({
  name,
  replace,
  affected,
}: CreateUseReplaceArgs): Flux.UseUpdate<ReplaceParams, ReplaceResult> =>
  Flux.createUpdate<ReplaceParams, ReplaceResult>({
    name,
    verbs: REPLACE,
    update: async ({ client, data }) => {
      const devices = await affected(client, data.key);
      const tasks = await client.tasks.retrieve({ where: { devices } });
      const refit = await replace(client, data);
      // A task whose channels are all off cannot start.
      const idle = refit == null ? 0 : refit.allOff.length;
      return { ...data, restart: tasks.length > idle };
    },
  }).useUpdate;
