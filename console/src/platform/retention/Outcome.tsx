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
import { Text } from "@synnaxlabs/lyra/text";
import { Size, type TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import type { Outcome as Data } from "@/platform/retention/data";
import { nameKeep } from "@/platform/retention/rule";
import { SavedData } from "@/platform/saved-data";

const CLOCK = new Intl.DateTimeFormat("en-US", {
  hourCycle: "h23",
  hour: "2-digit",
  minute: "2-digit",
});

/** Names a time of the next day: "today at 14:05", or "tomorrow at 14:05". */
export const nameStart = (starts: TimeStamp, now: TimeStamp): string => {
  const [day, today] = [starts, now].map((time) => time.toString("date", "local"));
  return `${day === today ? "today" : "tomorrow"} at ${CLOCK.format(starts.date())}`;
};

export interface OutcomeProps {
  /** Absent until the saved data is read. */
  outcome?: Data;
  /** The time that the rule keeps data. Absent when it deletes nothing. */
  keep?: TimeSpan;
  /** The size that the rule deletes when it starts, as the Core says it. */
  first?: Size;
  /** When the rule starts to delete. Absent when it already does. */
  starts?: TimeStamp;
  now: TimeStamp;
  /** What failed on the way to the outcome, if its error is set. */
  failure: Pick<SavedData.FailureProps, "message" | "retry"> & { error?: Error };
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** Shows what the rule deletes when it starts, and the ranges that lose data. */
export const Outcome = ({
  outcome,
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
  if (outcome == null) return <SavedData.Outcome />;
  if (keep == null)
    return (
      <SavedData.Outcome>
        <SavedData.Total title="Nothing is deleted">
          <Text.Text color={11}>The Core keeps all of this data.</Text.Text>
        </SavedData.Total>
      </SavedData.Outcome>
    );
  const { sizes, losers } = outcome;
  const size = (starts == null ? undefined : first) ?? sizes.get("goes") ?? Size.ZERO;
  const later = `data is deleted when it gets older than ${nameKeep(keep)}.`;
  let when = "in the next 24 hours";
  if (starts != null) when = nameStart(starts, now);
  const lost = losers.reduce((sum, { size }) => sum.add(size), Size.ZERO);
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
      <SavedData.Losers
        heading={
          losers.length === 0 ? undefined : (
            <Text.Text weight={500} status="warning">
              <Icon.Warning />
              {`${pluralize("range", losers.length, true)} ${losers.length === 1 ? "loses" : "lose"} ${lost.toString("semantic")}`}
            </Text.Text>
          )
        }
        onHover={onHover}
      >
        {losers.length === 0 && "No range loses data."}
        {losers.map(({ range: { key, name, timeRange }, size }) => (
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
              {size.toString("semantic")}
            </Text.Text>
          </SavedData.RangeLine>
        ))}
      </SavedData.Losers>
    </SavedData.Outcome>
  );
};
