// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, lineplot } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, LinePlot, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Origin } from "@/platform/origin";
import { Session } from "@/session";

const SEARCH_QUERY: Channel.ListQuery = {
  where: {
    not: { dataType: { in: LinePlot.UNPLOTTABLE_DATA_TYPES } },
    or: [{ virtual: false }, { calculated: true }],
  },
};

export interface YAxisChannelSelectProps extends Omit<
  Input.ItemProps,
  "onChange" | "children" | "label"
> {
  axisKey: lineplot.YAxisKey;
}

export const YAxisChannelSelect = ({
  axisKey,
  ...rest
}: YAxisChannelSelectProps): ReactElement => {
  const value = LinePlot.useYAxisChannels({ axisKey });
  const dispatch = LinePlot.useSingleDispatch();
  const { cores } = Origin.useOfRanges(LinePlot.useRanges({}).map(Session.Range.keyOf));
  const findSame = Origin.useFindSame(cores);
  const handleError = Status.useErrorHandler();
  const set = (channels: channel.Key[]) =>
    dispatch(lineplot.setChannels({ axisKey, channels }));
  // A plot with tests of several Cores takes and drops a path on all of them at once.
  const handleChange = (channels: channel.Key[]) => {
    if (cores.length < 2) return set(channels);
    const added = channels.filter((key) => !value.includes(key));
    const removed = value.filter((key) => !channels.includes(key));
    handleError(async () => {
      const [alsoAdded, alsoRemoved] = await Promise.all([
        findSame(added),
        findSame(removed),
      ]);
      const kept = channels.filter((key) => !alsoRemoved.includes(key));
      set([...kept, ...alsoAdded.filter((key) => !kept.includes(key))]);
    }, "Failed to change the channels of the other Cores");
  };
  return (
    <Input.Item x label={LinePlot.axisLabel(axisKey)} {...rest}>
      <Channel.SelectMultiple
        value={value}
        query={SEARCH_QUERY}
        onChange={handleChange}
        grouping={cores.length < 2 ? undefined : Origin.pathGrouping(cores)}
        full="x"
        location="top"
      />
    </Input.Item>
  );
};

/** Says which Core has no line for a channel of the plot, and adds the line if it can. */
export const AbsentChannels = (): ReactElement | null => {
  const y1 = LinePlot.useYAxisChannels({ axisKey: "y1" });
  const y2 = LinePlot.useYAxisChannels({ axisKey: "y2" });
  const { cores } = Origin.useOfRanges(LinePlot.useRanges({}).map(Session.Range.keyOf));
  const absent = Origin.useAbsent([...y1, ...y2], cores);
  const paths = Origin.useOfChannels([...y1, ...y2]);
  const dispatch = LinePlot.useSingleDispatch();
  if (absent.length === 0) return null;
  const add = ({ key, path }: Origin.Absent) => {
    if (key == null) return;
    const [axisKey, channels]: [lineplot.YAxisKey, channel.Key[]] = y1.some(
      (k) => paths.get(k)?.path === path,
    )
      ? ["y1", y1]
      : ["y2", y2];
    dispatch(lineplot.setChannels({ axisKey, channels: [...channels, key] }));
  };
  return (
    <Flex.Box x align="center" gap="medium" className={ABSENT_CLASS} wrap>
      {absent.map((a) => (
        <Flex.Box x align="center" gap="small" key={`${a.core}/${a.path}`}>
          <Text.Text level="small" color={9}>
            {a.key == null
              ? `${a.core} has no channel ${a.path}`
              : `${a.path} of ${a.core} is not in this plot`}
          </Text.Text>
          {a.key != null && (
            <Button.Button size="tiny" variant="outlined" onClick={() => add(a)}>
              Add
            </Button.Button>
          )}
        </Flex.Box>
      ))}
    </Flex.Box>
  );
};

const ABSENT_CLASS = CSS.BE("line-plot", "toolbar", "data-absent");

export interface XAxisChannelSelectProps extends Omit<
  Input.ItemProps,
  "onChange" | "children" | "label"
> {
  axisKey: lineplot.XAxisKey;
}

const BADGE_CLASS = CSS.BE("line-plot", "x-time-badge");

// Key 0 means no X channel: each Y channel plots against its own time.
const TIME_OPTION = (
  <Flex.Box className={CSS.BE("line-plot", "x-time")} full="x">
    <Select.Item<channel.Key>
      itemKey={0}
      textValue="Time"
      label={
        <>
          Time
          <Input.AutoBadge className={BADGE_CLASS} />
        </>
      }
    >
      <Icon.Time />
      <Text.Text>
        Time
        <Input.AutoBadge className={BADGE_CLASS} />
      </Text.Text>
      <Select.ItemDescription>
        Automatically uses each channel's time. Best for most needs.
      </Select.ItemDescription>
    </Select.Item>
  </Flex.Box>
);

export const XAxisChannelSelect = ({
  axisKey,
  ...rest
}: XAxisChannelSelectProps): ReactElement => {
  const value = LinePlot.useXAxisChannel({ axisKey });
  const { kind } = LinePlot.useXAxis({ axisKey });
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const dispatch = LinePlot.useSingleDispatch();
  // The kind of the axis follows the data type of the channel, so the channel is
  // fetched before the dispatch.
  const handleChange = (key: channel.Key | null) =>
    handleError(async () => {
      if (key == null || key === 0)
        return dispatch(
          lineplot.setXChannel(lineplot.xChannelPayload(undefined, kind)),
        );
      if (client == null) throw new DisconnectedError();
      const ch = await client.channels.retrieve(key);
      dispatch(lineplot.setXChannel(lineplot.xChannelPayload(ch, kind)));
    }, "Failed to set the x channel");
  return (
    <Input.Item x label={LinePlot.axisLabel(axisKey)} {...rest} grow>
      <Channel.SelectSingle
        value={value ?? 0}
        onChange={handleChange}
        allowNone
        query={SEARCH_QUERY}
        variant="floating"
        location="top"
        icon={<Icon.Time />}
        footer={TIME_OPTION}
      />
    </Input.Item>
  );
};
