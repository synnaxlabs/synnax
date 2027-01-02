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
  /** The record that owns the status. */
  owner: resource.ID;
  details: unknown;
}

const MESSAGE = "Listed record degraded";

/** Sets a warning that the owner holds, and expects the watched list to show it. */
export const expectListedStatus = async ({
  client,
  list,
  owner,
  details,
}: ExpectListedStatusArgs): Promise<void> => {
  onTestFinished(list.onChange(() => {}));
  await list.retrieve();
  await client.statuses.set({
    owner,
    details,
    variant: "warning",
    message: MESSAGE,
    time: TimeStamp.now(),
  });
  await expect
    .poll(
      () => list.getCached()?.records.find((r) => r.key === owner.key)?.status?.message,
    )
    .toBe(MESSAGE);
};
