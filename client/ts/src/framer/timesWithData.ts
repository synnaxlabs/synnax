// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { type CrudeTimeRange, TimeRange } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import type { ChannelRetriever } from "@/framer/adapter";
import { checkNoTime } from "@/framer/frame";
import type { project } from "@/project";

const reqZ = z.object({ key: channel.keyZ, bounds: TimeRange.z });

const resZ = z.object({ timeRanges: TimeRange.z.array() });

/** Reads the time ranges in tr that a channel holds stored samples for. */
export const timesWithData = async (
  client: UnaryClient,
  retrieveChannels: ChannelRetriever,
  tr: CrudeTimeRange,
  ch: channel.Lookup | channel.Payload,
  project?: project.Lookup,
): Promise<TimeRange[]> => {
  const lookups = channel.lookups(ch);
  checkNoTime(lookups);
  const [{ key }] = await retrieveChannels(lookups, { project });
  const { timeRanges } = await client.send(
    "/frame/times-with-data",
    { key, bounds: new TimeRange(tr) },
    reqZ,
    resZ,
  );
  return timeRanges;
};
