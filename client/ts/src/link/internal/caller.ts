// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@/installation";
import type { Key } from "@/link/types.gen";
import type { rack } from "@/rack";
import type { task } from "@/task";

interface Named<K> {
  key: K;
  name: string;
}

/** The calls to one Core that plan and make its update. A client has them all. */
export interface UpdateCaller {
  installation: installation.Client;
  racks: Pick<rack.Client, "retrieveUpdate" | "requestUpdate"> & {
    retrieve: (request: {
      where: { embedded: { eq: boolean } };
    }) => Promise<Named<rack.Key>[]>;
  };
  tasks: {
    retrieve: (request: {
      where: { rack: { eq: rack.Key }; internal: { eq: boolean } };
      includeStatus: true;
    }) => Promise<(Named<task.Key> & { status?: { details: { running: boolean } } })[]>;
  };
  links: {
    retrieve: (request: {
      includeStatus: true;
    }) => Promise<
      (Named<Key> & { status?: { details: { cluster?: string; version?: string } } })[]
    >;
    open: (key: Key) => LinkedCaller | Promise<LinkedCaller>;
  };
}

/** The calls to a Core over a link. */
export interface LinkedCaller extends UpdateCaller {
  close: () => Promise<void>;
}

/** The calls to the Core where the person works. */
export interface OwnCaller extends UpdateCaller {
  connect: () => Promise<{
    details: { clusterKey: string; coreName?: string; nodeVersion?: string };
  }>;
}
