// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { filter } from "@synnaxlabs/x";

import type { Key, Payload, Where } from "@/channel/types.gen";
import type { Lines } from "@/channel/where.gen";
import { group } from "@/group";
import { project } from "@/project";

/**
 * @returns the typed lines of a channel Where. The built-in line checks the keys that
 * builtins returns, and only the Core checks it while builtins returns null. Only the
 * Core checks a path or the groups under a group, since it holds the groups.
 */
export const createLines = (builtins: () => Set<Key> | null): Lines => ({
  ...group.MEMBER_LINES,
  ...project.MEMBER_LINES,
  get builtin() {
    const keys = builtins();
    if (keys == null) return null;
    return (ch: Payload, value: filter.Bool) =>
      filter.matchesSet(value, keys.has(ch.key));
  },
  leaseholder: (ch, value) => filter.matchesSet(value, ch.leaseholder),
  virtual: (ch, value) => ch.virtual === value,
  calculated: (ch, value) => ch.calculated === value,
  global: (ch, value) => (ch.project == null) === value,
  path: null,
  within: null,
  used: null,
  devices: null,
});

/** @returns true if where has a line that depends on the records that use a channel. */
export const checksUses = (where?: Where): boolean =>
  where != null &&
  (where.used != null ||
    where.devices != null ||
    where.and?.some(checksUses) === true ||
    where.or?.some(checksUses) === true ||
    checksUses(where.not));
