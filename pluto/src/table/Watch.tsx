// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { memo, type ReactElement } from "react";

import { Aether } from "@/aether";
import { table } from "@/table/aether";
import { Cell } from "@/table/cells";
import { type ReadoutGroup, useReadoutGroups } from "@/table/queries";
import { Options } from "@/vis/options";
import { Readout } from "@/vis/readout";

interface GroupProps extends Pick<ReadoutGroup, "channel" | "enumeration" | "cells"> {
  received: boolean;
  stale: boolean;
  /** Whether the newest value names no entry of the enumeration. */
  unmatched: boolean;
}

// Memoized, so a channel that changes renders no other.
const Group = memo(
  ({ channel, enumeration, cells, received, stale, unmatched }: GroupProps): null => {
    const { kind, loading, unreadable, deleted } = Readout.useKind({
      channel,
      enumeration,
    });
    Cell.useProblems(cells, {
      channel,
      received,
      stale,
      unmatched: kind === "name" && !loading && received && unmatched,
      unreadable,
      deleted: deleted ? [channel] : [],
    });
    return null;
  },
);
Group.displayName = "Table.Watch.Group";

interface GroupsProps {
  /** The readouts to watch. They take their names from one enumeration or from none. */
  groups: ReadoutGroup[];
}

const Groups = ({ groups }: GroupsProps): ReactElement => {
  const { enumeration } = groups[0];
  const { states, loading } = Options.use(enumeration);
  const {
    reported: { received, stale, unmatched },
  } = Aether.useControlled({
    type: table.Watch.TYPE,
    schema: table.Watch.stateZ,
    props: {
      reads: groups.map(({ key, channel, stalenessTimeout }) => ({
        key,
        channel,
        stalenessTimeout,
      })),
      named:
        loading || enumeration == null ? null : states.map(({ value }) => ({ value })),
    },
    select: ({ received, stale, unmatched }) => ({ received, stale, unmatched }),
  });
  const facts = {
    received: new Set(received),
    stale: new Set(stale),
    unmatched: new Set(unmatched),
  };
  return (
    <>
      {groups.map(({ key, channel, cells }) => (
        <Group
          key={key}
          channel={channel}
          enumeration={enumeration}
          cells={cells}
          received={facts.received.has(key)}
          stale={facts.stale.has(key)}
          unmatched={facts.unmatched.has(key)}
        />
      ))}
    </>
  );
};

/**
 * Watch tells the table what is wrong with its readouts, also with the ones that are
 * not on the page. Readouts that lose their data the same way cost one source in the
 * worker.
 */
export const Watch = (): ReactElement => {
  const groups = useReadoutGroups();
  return (
    <>
      {[...Map.groupBy(groups, ({ enumeration }) => enumeration)].map(
        ([key, group]) => (
          <Groups key={key ?? ""} groups={group} />
        ),
      )}
    </>
  );
};
