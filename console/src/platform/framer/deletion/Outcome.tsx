// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { framer, ranger } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow, useSpinner } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { compare, type Size, type TimeRange, TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Loss, Source } from "@/platform/framer/deletion/data";
import { SavedData } from "@/platform/saved-data";

const B = "delete-data";

/** The share of a delete that must come back as disk space to count as all of it. */
const MOST = 0.75;

const LARGEST_FIRST = compare.reverse(
  compare.by<framer.RangeLoss, number>(({ size }) => size.valueOf(), compare.numbers),
);

const describeSpan = ({ start, end }: TimeRange, now: TimeStamp): string => {
  const [first, last] = [start, end].map((t) => Telem.Text.formatDate(t, now));
  return first === last ? `on ${first}` : `from ${first} to ${last}`;
};

const describeSource = (
  { channels, withData, size }: Source,
  stored: TimeRange,
  now: TimeStamp,
): string => {
  const all = pluralize("channel", channels.length, true);
  const holders =
    withData === channels.length ? all : `${withData.toLocaleString()} of ${all}`;
  const saved = `${size.toString("semantic")} of saved data`;
  return `${holders} with ${saved}, ${describeSpan(stored, now)}.`;
};

/** The sizes beside the channels leave out the timestamps that the channels share. */
const describeTimestamps = ({ size, timestamps }: Source): string => {
  const shared = timestamps.toString("semantic");
  const same = size.toString("semantic") === size.sub(timestamps).toString("semantic");
  return same ? "" : ` ${shared} of it is timestamps.`;
};

// A file that also holds data that stays gives its space back later, or never.
const describeSpace = ({ size, freed }: framer.DeletePreview): string => {
  if (freed.isZero)
    return "No disk space comes back yet. The files also hold data that stays.";
  if (freed.valueOf() >= size.valueOf() * MOST)
    return "The disk space comes back in the next few minutes.";
  return `${freed.toString("semantic")} of disk space comes back in the next few minutes. The rest shares files with data that stays.`;
};

const describeRanges = (
  count: number,
  size: Size,
  keep: boolean,
  others: boolean,
): string => {
  const one = count === 1;
  if (others)
    return `${pluralize("other range", count, true)} also ${one ? "loses" : "lose"} data`;
  const ranges = pluralize("range", count, true);
  const amount = size.toString("semantic");
  if (keep) return `${ranges} ${one ? "keeps its" : "keep their"} ${amount}`;
  return `${ranges} ${one ? "loses" : "lose"} ${amount}`;
};

export interface OutcomeProps {
  /** Absent until it is read, and when the user can delete the data but not read it. */
  source?: Source;
  loss: SavedData.Loaded<Loss>;
  /** The time to delete, or null until it is set. */
  timeRange: TimeRange | null;
  /** The range that the delete is of. */
  range?: ranger.Key;
  /** Whether a chosen channel holds video. */
  video: boolean;
  drawn: SavedData.DrawnRange[];
  keepRanges: boolean;
  onKeepRangesChange: (keepRanges: boolean) => void;
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
}

/** Shows what the delete takes, or what is missing before it can say so. */
export const Outcome = ({
  source,
  loss,
  timeRange,
  ...rest
}: OutcomeProps): ReactElement => {
  const now = useNow(Telem.Text.nextMidnight);
  if (timeRange != null && !timeRange.isValid)
    return (
      <SavedData.Outcome>
        <Status.Summary
          variant="error"
          message="The end time is before the start time"
        />
      </SavedData.Outcome>
    );
  if (timeRange == null) {
    if (source?.stored == null) return <SavedData.Outcome />;
    return (
      <SavedData.Outcome>
        <Flex.Box y gap="small">
          <Text.Text>
            {describeSource(source, source.stored, now)}
            {describeTimestamps(source)}
          </Text.Text>
          <Text.Text color={9}>Choose a time to see what will be deleted.</Text.Text>
        </Flex.Box>
      </SavedData.Outcome>
    );
  }
  if (loss.error != null && loss.value == null)
    return (
      <SavedData.Outcome>
        <SavedData.Failure error={loss.error} retry={loss.retry} />
      </SavedData.Outcome>
    );
  if (loss.value == null) return <SavedData.Outcome />;
  if (loss.value.all.size.isZero)
    return (
      <SavedData.Outcome>
        <Text.Text color={9}>Nothing to delete. No saved data at this time.</Text.Text>
      </SavedData.Outcome>
    );
  return (
    <Losses
      source={source}
      loss={loss.value}
      loading={!loss.current}
      timeRange={timeRange}
      {...rest}
    />
  );
};

interface LossesProps extends Omit<OutcomeProps, "loss" | "timeRange"> {
  loss: Loss;
  loading: boolean;
  timeRange: TimeRange;
}

const Losses = ({
  source,
  loss: { all, outsideRanges },
  loading,
  timeRange,
  range,
  video,
  drawn,
  keepRanges,
  onKeepRangesChange,
  hovered,
  onHover,
}: LossesProps): ReactElement => {
  const spinning = useSpinner(loading);
  const taken = keepRanges ? outsideRanges : all;
  const nothing = taken.size.isZero;
  const ranges = all.ranges.filter(({ key }) => key !== range).sort(LARGEST_FIRST);
  const count = ranges.length + all.hiddenRanges;
  const toEnd = timeRange.end.equals(TimeStamp.MAX);
  const whole = toEnd && timeRange.start.equals(TimeStamp.MIN) && !keepRanges;
  const live = toEnd && source != null ? source.live : 0;
  let heading: ReactElement | undefined;
  if (count > 0)
    heading = (
      <>
        <Text.Text weight={500} status={keepRanges ? undefined : "warning"}>
          {keepRanges ? <Icon.Range /> : <Icon.Warning />}
          {describeRanges(count, all.inRanges, keepRanges, range != null)}
        </Text.Text>
        {range == null && (
          <Flex.Box x align="center" gap="small" el="label">
            <Input.Checkbox value={keepRanges} onChange={onKeepRangesChange} />
            <Text.Text weight={450}>Keep ranges</Text.Text>
          </Flex.Box>
        )}
      </>
    );
  return (
    <SavedData.Outcome>
      <SavedData.Total
        title={
          <>
            {nothing ? "Nothing to delete" : taken.size.toString("semantic")}
            {spinning && <Icon.Loading />}
          </>
        }
      >
        <Text.Text color={11}>
          {nothing ? "All of the data at this time is in ranges." : "will be deleted"}
        </Text.Text>
        {!nothing && (
          <Text.Text level="small" color={9}>
            {describeSpace(taken)}
            {whole && source != null && describeTimestamps(source)}
          </Text.Text>
        )}
        {!nothing && live > 0 && (
          <Text.Text level="small" color={9}>
            {live === 1
              ? "1 channel is live. It keeps saving new data."
              : `${live.toLocaleString()} channels are live. They keep saving new data.`}
          </Text.Text>
        )}
        {!nothing && video && !toEnd && (
          <Text.Text level="small" color={9}>
            Video channels keep the frames that the video after this time needs to play.
          </Text.Text>
        )}
      </SavedData.Total>
      <SavedData.RangeLosses heading={heading} onHover={onHover}>
        {count === 0 &&
          (range == null ? "No range loses data." : "No other range loses data.")}
        {ranges.map(({ key, name, size }) => {
          const { timeRange, color } = drawn.find((r) => r.key === key) ?? {};
          return (
            <SavedData.RangeLine
              key={key}
              rangeKey={key}
              name={name}
              timeRange={timeRange}
              color={color}
              hovered={key === hovered}
              onHover={onHover}
            >
              <Text.Text level="small" color={keepRanges ? 9 : 11}>
                {keepRanges ? "Kept" : size.toString("semantic")}
              </Text.Text>
            </SavedData.RangeLine>
          );
        })}
        {all.hiddenRanges > 0 && (
          <Text.Text level="small" color={9} className={CSS.BE(B, "hidden")}>
            {pluralize("range", all.hiddenRanges, true)} that you cannot see
          </Text.Text>
        )}
      </SavedData.RangeLosses>
    </SavedData.Outcome>
  );
};
