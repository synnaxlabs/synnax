// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type replication, resource } from "@synnaxlabs/client";

import type { ByCore, Stored } from "@/feature/cluster/replication/draft";
import { describe } from "@/feature/cluster/replication/lines";
import { findItem, type Item } from "@/feature/cluster/replication/tree";

type Policy = replication.policy.Policy;
type Source = replication.policy.Source;

const sourceOf = ({ every, cores }: Stored, core: string): Source | undefined => {
  const source = cores.find((s) => s.core === core);
  if (source != null || !every) return source;
  return { core, everything: true, targets: [], except: [] };
};

const clashOf = (
  own: Source,
  other: Source,
  tree: readonly Item[],
): string | undefined => {
  if (own.everything && other.everything) return "everything";
  const taken = new Set(other.targets.map((id) => resource.idToString(id)));
  const both = own.targets.filter((id) => taken.has(resource.idToString(id)));
  if (both.length === 0) return undefined;
  return describe(
    both.map((id) => ({
      type: id.type,
      name: findItem(tree, resource.idToString(id))?.name,
    })),
  );
};

/**
 * @returns why the Core with the policies would refuse a new one, by each Core that
 * sends. At most one policy may name a part. A part inside another one is no clash, as
 * the nearest policy decides there.
 * @param others - The other policies on the Core that gets the copies.
 */
export const clashesOf = (
  stored: Stored,
  others: readonly Policy[],
  senders: readonly string[],
  trees: ByCore<readonly Item[]>,
): Map<string, string> => {
  const clashes = new Map<string, string>();
  senders.forEach((core) => {
    const own = sourceOf(stored, core);
    if (own == null) return;
    for (const policy of others) {
      const other = sourceOf(policy, core);
      const what = other && clashOf(own, other, trees.get(core) ?? []);
      if (what == null) continue;
      clashes.set(core, `Another policy already copies ${what}`);
      return;
    }
  });
  return clashes;
};
