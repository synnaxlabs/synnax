// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { metrics } from "@synnaxlabs/client";
import { Size } from "@synnaxlabs/x";

import type { Member } from "@/feature/cluster/members";

/** A disk of 100 GB, 60% full, that gets 20 GB more in the next 24 hours. */
export const createLoad = (load: Partial<metrics.Load> = {}): metrics.Load => ({
  cpu: 10,
  memory: 20,
  recording: Size.kilobytes(300),
  disk: {
    size: Size.gigabytes(100),
    free: Size.gigabytes(40),
    reserve: Size.gigabytes(10),
  },
  filling: Size.gigabytes(20),
  ...load,
});

/** A Core that is up, with its name as its key. */
export const createMember = (name: string, member: Partial<Member> = {}): Member => ({
  key: name,
  name,
  state: "connected",
  message: "Connected",
  failed: [],
  load: createLoad(),
  kept: [],
  ...member,
});
