// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, TimeStamp } from "@synnaxlabs/x";
import { expect, onTestFinished } from "vitest";

import type Synnax from "@/client";
import type { resource } from "@/resource";

interface StatusedList {
  retrieve: () => Promise<unknown>;
  getCached: () =>
    { records: Array<{ key: string; status?: { message: string } }> } | undefined;
  onChange: (handler: () => void) => destructor.Destructor;
}

export interface ExpectListedStatusArgs {
  client: Synnax;
  /** A list that holds the record and includes statuses. */
  list: StatusedList;
  /** The key of the record in the list. */
  key: string;
  /** The status that the record owns. */
  status: { owner: resource.ID; name: string; details: unknown };
}

const MESSAGE = "Listed record degraded";

/** Sets a warning that the record owns, and expects the watched list to show it. */
export const expectListedStatus = async ({
  client,
  list,
  key,
  status,
}: ExpectListedStatusArgs): Promise<void> => {
  onTestFinished(list.onChange(() => {}));
  await list.retrieve();
  await client.statuses.set({
    ...status,
    variant: "warning",
    message: MESSAGE,
    time: TimeStamp.now(),
  });
  await expect
    .poll(() => list.getCached()?.records.find((r) => r.key === key)?.status?.message)
    .toBe(MESSAGE);
};
