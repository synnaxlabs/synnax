// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { math, Size, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import type { Effect } from "@/platform/retention/data";
import { nameKeep } from "@/platform/retention/rule";
import { SavedData } from "@/platform/saved-data";

/** Names a time of the next day: "today at 14:05", or "tomorrow at 14:05". */
export const nameStart = (starts: TimeStamp, now: TimeStamp): string => {
  const day = Telem.Text.describeDay(starts, now).toLowerCase();
  return `${day} at ${Telem.Text.formatTime(starts, TimeSpan.MINUTE)}`;
};

export interface OutcomeProps {
  /** Absent until the saved data is read. */
  effect?: Effect;
  /** The time that the rule keeps data. Absent when it deletes nothing. */
  keep?: TimeSpan;
  /** The size that the rule deletes when it starts, as the Core says it. */
  first?: Size;
  /** When the rule starts to delete. Absent when it already does. */
  starts?: TimeStamp;
  now: TimeStamp;
  /** What failed on the way to the effect, if its error is set. */
  failure: Pick<SavedData.FailureProps, "message" | "retry"> & { error?: Error };
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** Shows what the rule deletes when it starts, and the ranges that lose data. */
export const Outcome = ({
  effect,
  keep,
  first,
  starts,
  now,
  failure: { error, ...failure },
  hovered,
  onHover,
}: OutcomeProps): ReactElement => {
  if (error != null)
    return (
      <SavedData.Outcome>
        <SavedData.Blank>
          <SavedData.Failure error={error} {...failure} />
        </SavedData.Blank>
      </SavedData.Outcome>
    );
  if (effect == null) return <SavedData.Outcome />;
  if (keep == null)
    return (
      <SavedData.Outcome>
        <SavedData.Total title="Nothing is deleted">
          <Text.Text color={11}>The Core keeps all of this data.</Text.Text>
        </SavedData.Total>
      </SavedData.Outcome>
    );
  const { sizes, losses } = effect;
  const goes = sizes.get("goes") ?? Size.ZERO;
  const size = (starts == null ? undefined : first) ?? goes;
  // The size from the Core leaves out timestamps that other channels still use, and the
  // sizes of the ranges do not.
  const share = goes.isZero ? 1 : Math.min(1, size.valueOf() / goes.valueOf());
  const later = `data is deleted when it gets older than ${nameKeep(keep)}.`;
  let when = "in the next 24 hours";
  if (starts != null) when = nameStart(starts, now);
  const lost = math.sum(losses.map(({ size }) => size.valueOf()));
  return (
    <SavedData.Outcome>
      {size.isZero ? (
        <SavedData.Total title="Nothing to delete">
          <Text.Text color={11}>
            {sizes.size === 0
              ? "No saved data yet."
              : "All of the saved data stays for now."}
          </Text.Text>
          <Text.Text level="small" color={9}>{`From now on, ${later}`}</Text.Text>
        </SavedData.Total>
      ) : (
        <SavedData.Total title={size.toString("semantic")}>
          <Text.Text color={11}>{`will be deleted ${when}`}</Text.Text>
          <Text.Text level="small" color={9}>{`After that, ${later}`}</Text.Text>
        </SavedData.Total>
      )}
      <SavedData.RangeLosses
        heading={
          losses.length === 0 ? undefined : (
            <Text.Text weight={500} status="warning">
              <Icon.Warning />
              {`${pluralize("range", losses.length, true)} ${losses.length === 1 ? "loses" : "lose"} ${SavedData.nameSize(lost * share)}`}
            </Text.Text>
          )
        }
        onHover={onHover}
      >
        {losses.length === 0 && "No range loses data."}
        {losses.map(({ range: { key, name, timeRange }, size }) => (
          <SavedData.RangeLine
            key={key}
            rangeKey={key}
            name={name}
            timeRange={timeRange}
            color={null}
            hovered={key === hovered}
            onHover={onHover}
          >
            <Text.Text level="small" color={11}>
              {SavedData.nameSize(size.valueOf() * share)}
            </Text.Text>
          </SavedData.RangeLine>
        ))}
      </SavedData.RangeLosses>
    </SavedData.Outcome>
  );
};
