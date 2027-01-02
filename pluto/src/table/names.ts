// Copyright 2026 Synnax Labs, Inc.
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

/** Channels by their name. Several channels can share one. */
export type Named = Map<string, channel.Payload[]>;

/** @returns the channels with each of the names. */
export const byName = (names: string[], channels: channel.Payload[]): Named => {
  const groups = Map.groupBy(channels, ({ name }) => name);
  return new Map(names.map((name) => [name, groups.get(name) ?? []]));
};

/** @returns the channels with each of the names, from the Core. */
export const findByName = async (client: Synnax, names: string[]): Promise<Named> => {
  if (names.length === 0) return new Map();
  const found = await client.channels.retrieve({ where: { name: { in: names } } });
  return byName(names, found);
};

/**
 * @returns the text for cells whose channel has no single match. Each entry holds the
 * names that could fit one of the cells.
 */
export const describeMissing = (missing: string[][]): string => {
  const listed = missing
    .slice(0, MAX_LISTED)
    .map((names) => names.map((name) => `\`${name}\``).join(" or "));
  const rest = missing.length - listed.length;
  if (rest > 0) listed.push(`${rest} more`);
  return `There is no single match for ${strings.naturalLanguageJoin(listed)}. Set the channels of these cells by hand.`;
};
