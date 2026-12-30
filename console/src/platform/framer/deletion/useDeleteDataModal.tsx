// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/deletion/DeleteData.css";

import {
  type channel,
  DisconnectedError,
  type group,
  type ranger,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useClock } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type Channel as PChannel, Ranger, Synnax } from "@synnaxlabs/pluto";
import { DataType, type TimeRange } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { loadLoss, loadSource } from "@/platform/framer/deletion/data";
import { MARKS } from "@/platform/framer/deletion/marks";
import { Outcome } from "@/platform/framer/deletion/Outcome";
import {
  type Time,
  TimeFields,
  timeRangeOf,
  withTimeRange,
} from "@/platform/framer/deletion/TimeFields";
import type { Edge } from "@/platform/framer/time/edges";
import { Timeline } from "@/platform/framer/time/Timeline";
import { useDrawnRanges } from "@/platform/framer/time/useDrawnRanges";
import { type Start, useStart } from "@/platform/framer/useStart";
import { Modals } from "@/platform/modals";
import { SavedData } from "@/platform/saved-data";

const B = "delete-data";

/** What the dialog starts with. With none, the user chooses what to delete from. */
export interface DeleteDataModalParams {
  channels?: channel.Key[];
  /** Starts with every channel in the folders, at any depth. */
  folders?: group.Key[];
  /** Starts with the time of the range, in every channel. */
  range?: ranger.Key;
}

const STORED: channel.Where = { virtual: false };
const STORED_QUERY: PChannel.ListQuery = { where: STORED };

const NO_KEYS: channel.Key[] = [];

/** @returns what the dialog starts with, or null when it has its channels. */
const startOf = ({ channels, folders, range }: DeleteDataModalParams): Start | null => {
  if (channels != null) return null;
  // A range holds no list of channels, so its data is that of every channel.
  return folders ?? (range == null ? null : "all");
};

const DeleteData = ({
  close,
  ...params
}: Modals.ContentProps<DeleteDataModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const clock = useClock();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const start = useStart(startOf(params), STORED, Channel.useChoices(STORED_QUERY));
  const { choices } = start;
  const { root } = choices;
  const diskSizes = Channel.useSizes();
  const [picked, setPicked] = useState<channel.Key[]>();
  const [time, setTime] = useState<Time>({
    kind: params.range == null ? undefined : "range",
    range: params.range,
  });
  const [keepOthers, setKeepOthers] = useState(false);
  const [lit, setLit] = useState<Edge>();
  const [hovered, setHovered] = useState<ranger.Key>();

  // A delete is of a fixed list of channels, so one that joins the folder stays out.
  if (picked == null && start.keys != null) setPicked(start.keys);
  const channels = picked ?? params.channels ?? NO_KEYS;
  const selection = client == null || channels.length === 0 ? null : channels.join();
  const [stored, setStored] = useState<TimeRange>();
  const near = SavedData.useRangesIn(selection == null ? undefined : stored);
  // A range that changes while the dialog is open changes what the delete takes.
  const version = SavedData.hashRanges(near.ranges ?? []);
  const source = SavedData.useLoaded(
    selection,
    async () => await loadSource(client!, channels, clock()),
    { version },
  );
  const next = source.value?.stored;
  if (next != null && stored?.equals(next) !== true) setStored(next);

  const inRange = time.kind === "range";
  // A delete in a range is of the range's own data, so there is nothing to keep.
  const keepRanges = keepOthers && !inRange;
  const { data: range } = Ranger.useResult(
    time.range == null ? null : { key: time.range },
  );
  const timeRange = timeRangeOf(time, range?.timeRange);
  const valid = timeRange?.isValid === true;
  const loss = SavedData.useLoaded(
    selection == null || !valid ? null : `${selection} ${timeRange.toString()}`,
    async () => await loadLoss(client!, channels, timeRange!),
    { version },
  );
  const taken = keepRanges ? loss.value?.outsideRanges : loss.value?.all;
  const size =
    taken == null || taken.size.isZero ? undefined : taken.size.toString("semantic");

  const held = source.value?.ranges ?? [];
  const drawn = useDrawnRanges(held.map(({ key }) => key)) ?? [];

  const handleDelete = (): void => {
    if (timeRange == null) return;
    const name = root == null ? "" : Channel.nameChoices(root, channels);
    close();
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        await client.delete(channels, timeRange, { keepRanges });
        addStatus({
          variant: "success",
          name,
          message: `Deleted ${size} of saved data`,
        });
      },
      { message: "Failed to delete saved data", name },
    );
  };

  const { value: saved } = source;
  const empty = saved != null && saved.stored == null;
  const selected = new Set(channels);
  const video =
    root != null &&
    Channel.leavesOf(root).some(
      ({ channel: { key, dataType } }) =>
        selected.has(key) && dataType.equals(DataType.VIDEO),
    );
  return (
    <SavedData.Frame>
      <Modal.Header icon={<Icon.Delete />}>Data.Delete</Modal.Header>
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
            value={time}
            onChange={setTime}
            disabled={empty}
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
            {empty && (
              <SavedData.Blank>These channels have no saved data</SavedData.Blank>
            )}
            {saved?.stored != null && (
              <Timeline
                channels={saved.channels}
                stored={saved.stored}
                ranges={drawn}
                sizes={new Map(held.map((r) => [r.key, r.size]))}
                timeRanges={valid ? [timeRange] : []}
                marks={MARKS}
                keepRanges={keepRanges}
                setsEnd={time.kind === "before"}
                focus={inRange ? range?.timeRange : undefined}
                lit={lit}
                hovered={hovered}
                onHover={setHovered}
                onPick={(key) => setTime({ ...time, kind: "range", range: key })}
                onChange={(next, edge) => setTime(withTimeRange(time, next, edge))}
              />
            )}
          </>
        }
        outcome={
          <Outcome
            source={saved}
            loss={loss}
            timeRange={timeRange}
            range={inRange ? time.range : undefined}
            video={video}
            drawn={drawn}
            keepRanges={keepRanges}
            onKeepRangesChange={setKeepOthers}
            hovered={hovered}
            onHover={setHovered}
          />
        }
      />
      <Modal.Footer>
        <Nav.Bar.Start>
          <Text.Text level="small" color={9} className={CSS.BE(B, "permanent")}>
            This cannot be undone.
          </Text.Text>
        </Nav.Bar.Start>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status="error"
            disabled={!loss.current || size == null}
            onClick={handleDelete}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            <Icon.Delete />
            {size == null ? "Delete" : `Delete ${size}`}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </SavedData.Frame>
  );
};

export const useDeleteDataModal = Modals.create<DeleteDataModalParams>(DeleteData);
