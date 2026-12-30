// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/download/Download.css";

import {
  type channel,
  DisconnectedError,
  type group,
  type ranger,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useClock } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type Channel as PChannel, Synnax } from "@synnaxlabs/pluto";
import { DataType, Size, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { loadSource } from "@/platform/framer/download/data";
import { MARKS } from "@/platform/framer/download/marks";
import { Chosen, type ListedTime, Times } from "@/platform/framer/download/Outcome";
import {
  closed,
  startingTime,
  type StartingTimeParams,
  type Time,
  timeRangesOf,
} from "@/platform/framer/download/time";
import { TimeFields } from "@/platform/framer/download/TimeFields";
import type { Edge } from "@/platform/framer/time/edges";
import { Timeline } from "@/platform/framer/time/Timeline";
import { useDrawnRanges } from "@/platform/framer/time/useDrawnRanges";
import { useStart } from "@/platform/framer/useStart";
import { Modals } from "@/platform/modals";
import { Runtime } from "@/platform/runtime";
import { SavedData } from "@/platform/saved-data";

const B = "download";

type Format = "csv" | "tdms";

const FORMAT_NAMES: Record<Format, string> = { csv: "CSV", tdms: "TDMS" };

const BROWSER_WARNING =
  "Large downloads are faster when the Console runs in Google Chrome or Microsoft Edge.";
// Browsers offer the streaming save picker only in a secure context.
const HTTPS_WARNING =
  "Large downloads are faster when the Console is served over HTTPS and runs in Google Chrome or Microsoft Edge.";

/** What the dialog starts with. With no time, that is the last hour of saved data. */
export interface DownloadModalParams extends StartingTimeParams {
  channels?: channel.Key[];
  /** Starts with every channel in the folders, at any depth. */
  folders?: group.Key[];
  /** The name of the file. */
  name: string;
  icon?: Icon.ReactElement;
}

/**
 * @returns whether a file can hold the samples of the channel: a stored channel or the
 * output of a calculation, but no video.
 */
export const isDownloadable = ({
  virtual,
  calculated,
  dataType,
}: channel.Channel): boolean =>
  (!virtual || calculated) && !dataType.equals(DataType.VIDEO);

// Matches the channels that isDownloadable accepts.
const DOWNLOADABLE: channel.Where = {
  not: { dataType: { eq: DataType.VIDEO } },
  or: [{ virtual: false }, { calculated: true }],
};
const CHANNEL_QUERY: PChannel.ListQuery = { where: DOWNLOADABLE };

const NO_KEYS: channel.Key[] = [];
const NO_SIZES: ReadonlyMap<ranger.Key, Size> = new Map();
const FACTOR_BOUNDS = { lower: 1, upper: Infinity };

const Download = ({
  channels: given,
  folders,
  name,
  icon,
  close,
  ...params
}: Modals.ContentProps<DownloadModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const clock = useClock();
  const handleError = Status.useErrorHandler();
  const download = Runtime.useDownload();
  const start = useStart(
    folders ?? null,
    DOWNLOADABLE,
    Channel.useChoices(CHANNEL_QUERY),
  );
  const { choices } = start;
  const { root } = choices;
  const diskSizes = Channel.useSizes();
  const [now] = useState(() => clock());
  const [picked, setPicked] = useState<channel.Key[]>();
  const [time, setTime] = useState(() => startingTime(params, now));
  // Where the timeline looks for "Between". A time that the user sets on the timeline
  // ends it, and the view stays.
  const [near, setNear] = useState(() =>
    time.kind === "between" ? TimeRange.merge(...time.between) : undefined,
  );
  const [format, setFormat] = useState<Format>("csv");
  const [downsampleFactor, setDownsampleFactor] = useState(1);
  const [lit, setLit] = useState<Edge>();
  const [hovered, setHovered] = useState<ranger.Key>();

  // A download is of a fixed list of channels, so one that joins a folder stays out.
  if (picked == null && start.keys != null) setPicked(start.keys);
  const channels = picked ?? given ?? NO_KEYS;
  const selection = client == null || channels.length === 0 ? null : channels.join();
  const source = SavedData.useLoaded(
    selection,
    async () => await loadSource(client!, channels),
  );
  const { value: saved } = source;
  const stored = saved?.stored;

  const nearby = SavedData.useRangesIn(stored);
  const ranges = nearby.ranges ?? [];
  const held = SavedData.useLoaded(
    selection == null || ranges.length === 0
      ? null
      : `${selection} ${SavedData.hashRanges(ranges)}`,
    async () => {
      const times = ranges.map(({ timeRange }) => timeRange);
      const { timeRanges: sizes } = await client!.diskUsage(channels, times);
      return new Map(ranges.map(({ key }, i) => [key, sizes[i]]));
    },
  );
  const sizes = held.value ?? NO_SIZES;
  const drawn =
    useDrawnRanges(
      ranges
        .map(({ key }) => key)
        .filter((key) => time.ranges.includes(key) || sizes.get(key)?.isZero === false),
    ) ?? [];
  const existing = useDrawnRanges(time.ranges);
  const chosen = (existing ?? []).toSorted((a, b) =>
    TimeRange.sort(a.timeRange, b.timeRange),
  );

  // With no sample to end at, and with no way to know of one, "Last" ends now.
  const unknown = client == null || source.error != null;
  const newest = saved?.newest ?? (unknown || saved != null ? now : undefined);
  const timeRanges = timeRangesOf(time, {
    ranges: chosen.map(({ timeRange }) => timeRange),
    newest,
    now,
  });
  let shown = timeRanges.map((timeRange) => closed(timeRange, now));
  const valid = shown.every(({ isValid }) => isValid);
  if (time.kind === "all") shown = stored == null ? [] : [stored];
  // The union below rounds its times, so what "Between" reads never comes from it.
  const span =
    shown.length === 0
      ? new TimeRange(now.sub(time.last), now)
      : TimeRange.merge(...shown);
  if (valid && shown.length > 1)
    shown = SavedData.union(shown.map(SavedData.viewOf)).map(SavedData.toTimeRange);
  // It waits for the source, so that a retry of the source brings it back too.
  const total = SavedData.useLoaded(
    selection == null || saved == null || !valid || shown.length === 0
      ? null
      : `${selection} ${shown.join()}`,
    async () => {
      const { timeRanges: parts } = await client!.diskUsage(channels, shown);
      return parts.reduce((sum, size) => sum.add(size), Size.ZERO);
    },
  );
  let failure: string | undefined;
  if (nearby.error != null) failure = "Failed to load the ranges";
  else if (total.error != null || held.error != null)
    failure = "Failed to read the saved data";
  const several = timeRanges.length > 1;
  const inRange = time.kind === "range";
  const ready =
    channels.length > 0 &&
    valid &&
    timeRanges.length > 0 &&
    // The newest sample of the channels before a change is not that of these.
    (time.kind !== "last" || source.current || unknown);

  const handleTimeChange = (next: Time): void => {
    if (next.kind === "between" && time.kind !== "between")
      setNear(TimeRange.merge(...next.between));
    setTime(next);
  };
  const handleToggle = (key: ranger.Key): void => {
    const rest = time.ranges.filter((k) => k !== key);
    const isPicked = rest.length < time.ranges.length;
    setTime({ ...time, ranges: isPicked ? rest : [...rest, key] });
  };
  const handleRemove = (index: number): void => {
    if (inRange) return handleToggle(chosen[index].key);
    setTime({ ...time, between: time.between.filter((_, i) => i !== index) });
  };
  const handleDownload = (): void =>
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        const opts = {
          reduction: { variant: "stride" as const, factor: downsampleFactor },
        };
        // "Last" also holds the samples that were saved since the dialog opened.
        const read =
          time.kind === "last"
            ? timeRanges.map(({ start }) => new TimeRange(start, TimeStamp.MAX))
            : timeRanges;
        const stream =
          format === "tdms"
            ? await client.readTDMS(read, channels, opts)
            : await client.readCSV(read, channels, opts);
        await download({ stream, name, extension: format, onDownloadStart: close });
      },
      { message: `Failed to download ${FORMAT_NAMES[format]} data`, name },
    );

  let focus: TimeRange | undefined;
  if (time.kind === "between") focus = near;
  else if (inRange && !several) focus = timeRanges.at(0);
  const times = timeRanges.map((timeRange, i): ListedTime => ({
    timeRange: closed(timeRange, now),
    range: inRange ? chosen[i] : undefined,
  }));
  return (
    <SavedData.Frame>
      <Modal.Header icon={icon}>Data.Download</Modal.Header>
      <SavedData.Cards
        side={
          <Channel.Chooser
            choices={choices}
            sizes={diskSizes}
            value={channels}
            onChange={setPicked}
          />
        }
        fields={
          <TimeFields
            value={{ ...time, ranges: existing?.map(({ key }) => key) ?? time.ranges }}
            onChange={handleTimeChange}
            shown={span}
            now={now}
            onLight={setLit}
          />
        }
        timeline={
          <>
            {start.error != null && channels.length === 0 && (
              <SavedData.Blank>
                <SavedData.Failure
                  message="Failed to load the channels"
                  error={start.error}
                  retry={start.retry}
                />
              </SavedData.Blank>
            )}
            {root != null && start.error == null && channels.length === 0 && (
              <SavedData.Blank>Select channels to see their saved data</SavedData.Blank>
            )}
            {source.error != null && (
              <SavedData.Blank>
                <SavedData.Failure error={source.error} retry={source.retry} />
              </SavedData.Blank>
            )}
            {saved != null && stored == null && (
              <SavedData.Blank>
                {saved.calculated
                  ? "Calculated channels save no data of their own. Choose a range or type a time."
                  : "These channels have no saved data"}
              </SavedData.Blank>
            )}
            {saved != null && stored != null && (
              <Timeline
                channels={saved.channels}
                stored={stored}
                ranges={drawn}
                sizes={sizes}
                timeRanges={valid ? timeRanges : []}
                marks={MARKS}
                picked={inRange && several ? new Set(time.ranges) : undefined}
                focus={focus}
                lit={lit}
                hovered={hovered}
                onHover={setHovered}
                onPick={(key) => setTime({ ...time, kind: "range", ranges: [key] })}
                onToggle={inRange && timeRanges.length > 0 ? handleToggle : undefined}
                onChange={(next) => {
                  setNear(undefined);
                  setTime({ ...time, kind: "between", between: [next] });
                }}
              />
            )}
          </>
        }
        outcome={
          <SavedData.Outcome>
            <Chosen
              time={time}
              shown={shown}
              size={total.value}
              failure={failure}
              allSaved={saved?.calculated === false}
              now={now}
            />
            {several && (
              <Times
                times={times}
                now={now}
                onRemove={handleRemove}
                hovered={hovered}
                onHover={setHovered}
              />
            )}
            <Flex.Box x gap="huge" className={CSS.BE(B, "format")}>
              <Input.Item label="Format" padHelpText={false}>
                <Select.Buttons<Format> value={format} onChange={setFormat}>
                  <Select.Item<Format> itemKey="csv">CSV</Select.Item>
                  <Select.Item<Format> itemKey="tdms">TDMS</Select.Item>
                </Select.Buttons>
              </Input.Item>
              <Input.Item label="Downsample factor" padHelpText={false}>
                <Input.Numeric
                  value={downsampleFactor}
                  onChange={setDownsampleFactor}
                  bounds={FACTOR_BOUNDS}
                  integer
                  className={CSS.BE(B, "factor")}
                />
              </Input.Item>
            </Flex.Box>
          </SavedData.Outcome>
        }
      />
      <Modal.Footer>
        <Nav.Bar.Start>
          {!Runtime.canStreamDownload() && (
            <Text.Text level="small" status="warning" className={CSS.BE(B, "warning")}>
              {window.isSecureContext ? BROWSER_WARNING : HTTPS_WARNING}
            </Text.Text>
          )}
        </Nav.Bar.Start>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            disabled={!ready}
            onClick={handleDownload}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            <Icon.DownloadData />
            Download
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </SavedData.Frame>
  );
};

export const useDownloadModal = Modals.create<DownloadModalParams>(Download);
