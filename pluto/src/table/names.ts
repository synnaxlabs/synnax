// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

// More names than this do not fit in a toast.
const MAX_LISTED = 4;

/** Channels by their handle. Several channels can share one in different folders. */
export type Named = Map<string, channel.Payload[]>;

/** @returns the channels with each of the handles, in any case. */
export const byHandle = (handles: string[], channels: channel.Payload[]): Named => {
  const groups = Map.groupBy(channels, ({ handle }) => handle.toLowerCase());
  return new Map(
    handles.map((handle) => [handle, groups.get(handle.toLowerCase()) ?? []]),
  );
};

/** @returns the channels with each of the handles, in any case, from the Core. */
export const findByHandle = async (
  client: Synnax,
  handles: string[],
): Promise<Named> => {
  if (handles.length === 0) return new Map();
  const found = await client.channels.retrieve({ where: { handle: { in: handles } } });
  return byHandle(handles, found);
};

/**
 * @returns the text for cells whose channel has no single match. Each entry holds the
 * handles that could fit one of the cells.
 */
export const describeMissing = (missing: string[][]): string => {
  const listed = missing
    .slice(0, MAX_LISTED)
    .map((handles) => handles.map((handle) => `\`${handle}\``).join(" or "));
  const rest = missing.length - listed.length;
  if (rest > 0) listed.push(`${rest} more`);
  return `There is no single match for ${strings.naturalLanguageJoin(listed)}. Set the channels of these cells by hand.`;
};
