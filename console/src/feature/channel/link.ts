// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { LinePlot } from "@/platform/lineplot";
import type { Link } from "@/platform/link";
import { Session } from "@/session";

export const useLink = (): Link.Handler => {
  const create = LinePlot.useCreate();
  return async ({ client, key }) => {
    const channel = await client.channels.retrieve(Number(key));
    create({
      project: channel.project,
      name: `${channel.name} Plot`,
      channels: { y1: [channel.key] },
      ranges: [Session.Range.RECENT_REF],
    });
  };
};
