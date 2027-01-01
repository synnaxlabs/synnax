// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, retention } from "@synnaxlabs/client";
import { Group, Retention, Synnax } from "@synnaxlabs/pluto";

import { SavedData } from "@/platform/saved-data";

const EVERY_RULE: retention.RetrieveMultipleParams = {};

/** The rule that applies to a channel, once it is known. */
interface Applied {
  /** Absent when no rule applies. */
  rule?: retention.Rule;
  /** Whether the rule is of the channel, not of something that holds it. */
  own: boolean;
}

/**
 * Asks the Core for the rule that applies to the channel, and again when a rule changes
 * or when the channel or a folder above it moves. Unlike {@link useTree}, it reads no
 * other channel.
 */
export const useApplied = ({
  key,
  group,
  project,
}: channel.Channel): Applied | undefined => {
  const client = Synnax.use();
  const rules = Retention.useResultList(EVERY_RULE).data;
  const folders = Group.useResultAncestors(
    group == null ? null : { keys: [group] },
  ).data;
  const { last } = SavedData.useLoaded(
    client == null || rules == null ? null : `${key} ${group} ${project}`,
    async () => (await client!.retentionRules.applied(key)).get(key) ?? null,
    {
      version: [
        ...(rules ?? []).map(
          ({ key, keep, target }) => `${key} ${keep?.hash()} ${target?.key}`,
        ),
        ...(folders ?? []).map(({ key, parent }) => `${key} ${parent?.key}`),
      ].join(),
    },
  );
  if (last === undefined) return undefined;
  if (last === null) return { own: false };
  const { target } = last;
  return { rule: last, own: target?.type === "channel" && target.key === String(key) };
};
