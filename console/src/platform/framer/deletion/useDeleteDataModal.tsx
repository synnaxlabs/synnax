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
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { type Channel as PChannel, Color, Ranger, Synnax } from "@synnaxlabs/pluto";
import { color, DataType } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { loadLoss, loadSource, useLoaded } from "@/platform/framer/deletion/data";
import type { DrawnRange, Edge } from "@/platform/framer/deletion/layout";
import { Outcome } from "@/platform/framer/deletion/Outcome";
import {
  type Time,
  TimeFields,
  timeRangeOf,
  withTimeRange,
} from "@/platform/framer/deletion/TimeFields";
import { Timeline } from "@/platform/framer/deletion/Timeline";
import { Modals } from "@/platform/modals";

const B = "delete-data";

/** What the dialog starts with. With none, the user chooses what to delete from. */
export interface DeleteDataModalParams {
  channels?: channel.Key[];
  /** Starts with every channel in the folders, at any depth. */
  folders?: group.Key[];
  /** Starts with the time of the range, in every channel. */
  range?: ranger.Key;
}

const STORED: PChannel.ListQuery = { where: { virtual: false } };

const NO_KEYS: channel.Key[] = [];

const keysOf = (channels: channel.Channel[]): channel.Key[] =>
  channels.map(({ key }) => key);

/** @returns the channels that the dialog starts with, once the choices load. */
const startingKeys = (
  { channels, folders, range }: DeleteDataModalParams,
  root?: Channel.Branch,
): channel.Key[] => {
  if (channels != null) return channels;
  if (root == null) return NO_KEYS;
  if (folders != null) return keysOf(Channel.channelsIn(root, folders));
  // A range holds no list of channels, so its data is that of every channel.
  return range == null ? NO_KEYS : keysOf(Channel.channelsOf(root));
};

const useDrawnRanges = (keys: ranger.Key[]): DrawnRange[] => {
  const ranges = Ranger.useResultMultiple({ keys }).data ?? [];
  const resolve = Color.useResolve();
  return ranges.map(({ key, name, timeRange, color: ref }) => {
    const resolved = resolve(ref);
    const hex = resolved == null ? undefined : color.hex(resolved);
    return { key, name, timeRange, color: hex };
  });
};

const DeleteData = ({
  close,
  ...params
}: Modals.ContentProps<DeleteDataModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const { root, error } = Channel.useChoices(STORED);
  const diskSizes = Channel.useSizes();
  const [picked, setPicked] = useState<channel.Key[]>();
  const [time, setTime] = useState<Time>({
    kind: params.range == null ? undefined : "range",
    range: params.range,
  });
  const [keepOthers, setKeepOthers] = useState(false);
  const [lit, setLit] = useState<Edge>();
  const [hovered, setHovered] = useState<ranger.Key>();

  const channels = picked ?? startingKeys(params, root);
  const selection = client == null || channels.length === 0 ? null : channels.join();
  const source = useLoaded(selection, async () => await loadSource(client!, channels));

  const inRange = time.kind === "range";
  // A delete in a range is of the range's own data, so there is nothing to keep.
  const keepRanges = keepOthers && !inRange;
  const { data: range } = Ranger.useResult(
    time.range == null ? null : { key: time.range },
  );
  const timeRange = timeRangeOf(time, range?.timeRange);
  const valid = timeRange?.isValid === true;
  const loss = useLoaded(
    selection == null || !valid ? null : `${selection} ${timeRange.toString()}`,
    async () => await loadLoss(client!, channels, timeRange!),
  );
  const taken = keepRanges ? loss.value?.outsideRanges : loss.value?.all;
  const size =
    taken == null || taken.size.isZero ? undefined : taken.size.toString("semantic");

  const held = source.value?.ranges ?? [];
  const drawn = useDrawnRanges(held.map(({ key }) => key));

  const handleDelete = (): void => {
    if (timeRange == null) return;
    const name = root == null ? undefined : Channel.nameChoices(root, channels);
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
    Channel.channelsOf(root).some(
      ({ key, dataType }) => selected.has(key) && dataType.equals(DataType.VIDEO),
    );
  return (
    <Modal.Frame className={CSS.B(B)}>
      <Modal.Header icon={<Icon.Delete />}>Data.Delete</Modal.Header>
      <Modal.Body justify="start" className={CSS.BE(B, "body")}>
        <div className={CSS.BE(B, "channels")}>
          {error != null && (
            <Flex.Box center full>
              <Status.Summary status={error} />
            </Flex.Box>
          )}
          {error == null && root == null && (
            <Blank>
              <Icon.Loading />
            </Blank>
          )}
          {root != null && (
            <Channel.Chooser
              root={root}
              sizes={diskSizes}
              value={channels}
              onChange={setPicked}
            />
          )}
        </div>
        <Flex.Box y empty className={CSS.BE(B, "time")}>
          <TimeFields
            value={time}
            onChange={setTime}
            disabled={empty}
            onLight={setLit}
          />
          <div className={CSS.BE(B, "timeline")}>
            {selection == null && (
              <Blank>Select channels to see their saved data</Blank>
            )}
            {empty && <Blank>These channels have no saved data</Blank>}
            {saved?.stored != null && (
              <Timeline
                channels={saved.channels}
                stored={saved.stored}
                ranges={drawn}
                sizes={new Map(held.map((r) => [r.key, r.size]))}
                timeRange={valid ? timeRange : null}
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
          </div>
        </Flex.Box>
        <Outcome
          source={source}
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
      </Modal.Body>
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
    </Modal.Frame>
  );
};

const Blank = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box center full>
    <Text.Text color={9}>{children}</Text.Text>
  </Flex.Box>
);

export const useDeleteDataModal = Modals.create<DeleteDataModalParams>(DeleteData);
