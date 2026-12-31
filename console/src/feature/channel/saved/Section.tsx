// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/saved/Section.css";

import { type channel, framer, type Synnax as Client } from "@synnaxlabs/client";
import { useClock } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { type Size, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { History } from "@/feature/channel/saved/History";
import { Rule } from "@/feature/channel/saved/Rule";
import { useActions } from "@/feature/channel/saved/useActions";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";
import { SavedData } from "@/platform/saved-data";
import { Session } from "@/session";

const REFRESH = TimeSpan.seconds(10);

interface Saved {
  size: Size;
  /** The size of the timestamps, which other channels can share. */
  timestamps: Size;
  /** Absent with no saved data. */
  stored?: TimeRange;
  live: boolean;
}

const load = async (
  client: Client,
  key: channel.Key,
  now: TimeStamp,
): Promise<Saved> => {
  const usage = await client.diskUsage([key]);
  const stored = SavedData.storedIn(usage);
  return {
    size: usage.channels[0].size,
    timestamps: usage.clocks.size,
    stored,
    live: stored != null && SavedData.isLive(stored, now),
  };
};

/** @returns the time of the picked bars, less what is outside the saved data. */
const timeRangeOf = (
  picked?: SavedData.View,
  stored?: TimeRange,
): TimeRange | undefined => {
  if (picked == null || stored == null) return undefined;
  const { start, end } = SavedData.toTimeRange(picked);
  return new TimeRange(
    TimeStamp.max(start, stored.start),
    TimeStamp.min(end, stored.end),
  );
};

interface PickedSizeProps {
  ch: channel.Channel;
  timeRange: TimeRange;
}

/** Shows how much a delete of the picked data takes, to a user who may delete it. */
const PickedSize = ({ ch, timeRange }: PickedSizeProps): ReactElement | null => {
  const client = Synnax.use();
  const canDelete = Access.useDeleteGranted(framer.resourceID(String(ch.key)));
  // After an error, the last size can be that of another pick, but the value cannot.
  const { value } = SavedData.useLoaded(
    client == null || !canDelete ? null : `${ch.key} ${SavedData.timeKey(timeRange)}`,
    async () => await client!.previewDelete([ch.key], timeRange),
  );
  if (value == null) return null;
  return (
    <Text.Text el="span" color="var(--pluto-primary-z)" overflow="nowrap">
      {value.size.toString("semantic")}
    </Text.Text>
  );
};

export interface SectionProps {
  ch: channel.Channel;
}

const Base = ({ ch }: SectionProps): ReactElement | null => {
  const client = Synnax.use();
  const clock = useClock();
  const visible = Session.Panel.useSelectIsSurfaceVisible();
  const [picked, setPicked] = useState<SavedData.View>();
  const { last, error, retry } = SavedData.useLoaded(
    client == null ? null : String(ch.key),
    async () => await load(client!, ch.key, clock()),
    { refresh: visible ? REFRESH : undefined },
  );
  const timeRange = timeRangeOf(picked, last?.stored);
  const actions = useActions(ch, timeRange);
  const header = { title: "Saved data", icon: <Icon.Database /> };
  if (last == null) {
    if (error == null) return null;
    return (
      <RecordPage.Section {...header}>
        <div className={CSS.BE("channel-saved", "failure")}>
          <SavedData.Failure error={error} retry={retry} />
        </div>
      </RecordPage.Section>
    );
  }
  const { stored, size, timestamps, live } = last;
  // With nothing saved, there is nothing to say.
  if (stored == null) return null;
  return (
    <RecordPage.Section
      {...header}
      detail={
        timeRange != null ? (
          <PickedSize ch={ch} timeRange={timeRange} />
        ) : (
          <Tooltip.Dialog location="right">
            {timestamps.isZero
              ? "The size on disk"
              : `Plus ${timestamps.toString("semantic")} of timestamps`}
            <Text.Text el="span" color={9} overflow="nowrap">
              {size.toString("semantic")}
            </Text.Text>
          </Tooltip.Dialog>
        )
      }
      actions={
        timeRange != null ? (
          <>
            {actions.map(({ key, name, icon, onClick }) => (
              <RecordPage.ActionButton key={key} tooltip={name} onClick={onClick}>
                {icon}
              </RecordPage.ActionButton>
            ))}
            <RecordPage.ActionButton
              tooltip="Clear"
              onClick={() => setPicked(undefined)}
            >
              <Icon.Close />
            </RecordPage.ActionButton>
          </>
        ) : (
          <Rule ch={ch} />
        )
      }
    >
      <History
        ch={ch}
        size={size}
        stored={stored}
        live={live}
        picked={picked}
        onPick={setPicked}
        actions={actions}
      />
    </RecordPage.Section>
  );
};

/** How much data the channel saved, when, and how long it stays. */
export const Section = ({ ch }: SectionProps): ReactElement | null => {
  const canRead = Access.useRetrieveGranted(framer.resourceID(String(ch.key)));
  if (!canRead || ch.payload.virtual) return null;
  return <Base ch={ch} />;
};
