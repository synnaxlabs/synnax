// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/deletion/DeleteData.css";

import {
  AuthError,
  type channel,
  DisconnectedError,
  type group,
  type ranger,
  status,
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
import { DataType, errors, type TimeRange } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import {
  type Growth,
  growthOf,
  loadLoss,
  loadSource,
  type Loss,
  pauseAfter,
  takenOf,
} from "@/platform/framer/deletion/data";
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
  /** Starts with this time, and shows it with some time around it. */
  timeRange?: TimeRange;
  /**
   * How long after each read of the saved data to read it again, because a delete also
   * takes the samples that arrive while the dialog is open.
   */
  refresh?: SavedData.Pause;
  /** Runs once the data is gone, which is after the dialog closes. */
  onDeleted?: () => void;
}

const STORED: PChannel.ListQuery = { where: { virtual: false } };

const NO_KEYS: channel.Key[] = [];

/** What to do after a delete that failed on its way. */
const PARTIAL = "Some of it may be gone. Delete it again to take the rest.";

/** What the user must look at before the delete goes on. */
const describeGrowth = (growth: Growth, shown: string): string => {
  if (growth === "range") return "Another range now loses data";
  if (growth === "kept") return "A range no longer keeps all of its data";
  return `There is more to delete than the ${shown} you saw`;
};

const CHECK_FAILED = "Failed to check what will be deleted";

/** Why the last press of the delete button deleted nothing. */
interface Stop {
  /** The delete that the user asked for. */
  of: string;
  status: Pick<Status.SummaryProps, "variant" | "message" | "description">;
  /** Whether the user was asked about a larger size, now or before. */
  askedSize: boolean;
}

const readLoss = async (
  ...args: Parameters<typeof loadLoss>
): Promise<{ loss: Loss } | { error: Error }> => {
  try {
    return { loss: await loadLoss(...args) };
  } catch (e) {
    return { error: errors.fromUnknown(e) };
  }
};

/** @returns the channels that the dialog starts with, once the choices load. */
const startingKeys = (
  { channels, folders, range }: DeleteDataModalParams,
  root?: Channel.Branch,
): channel.Key[] => {
  if (channels != null) return channels;
  if (root == null) return NO_KEYS;
  if (folders != null) return Channel.keysIn(root, folders);
  // A range holds no list of channels, so its data is that of every channel.
  return range == null ? NO_KEYS : Channel.keysOf(root);
};

const startingTime = ({ range, timeRange }: DeleteDataModalParams): Time =>
  timeRange == null
    ? { kind: range == null ? undefined : "range", range }
    : withTimeRange({}, timeRange);

const DeleteData = ({
  close,
  refresh = pauseAfter,
  onDeleted,
  ...params
}: Modals.ContentProps<DeleteDataModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const clock = useClock();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const choices = Channel.useChoices(STORED);
  const { root } = choices;
  const diskSizes = Channel.useSizes();
  const [picked, setPicked] = useState<channel.Key[]>();
  const [time, setTime] = useState<Time>(() => startingTime(params));
  const [keepOthers, setKeepOthers] = useState(false);
  const [lit, setLit] = useState<Edge>();
  const [hovered, setHovered] = useState<ranger.Key>();

  const channels = picked ?? startingKeys(params, root);
  // A delete is of a fixed list of channels, so one that joins the folder stays out.
  if (picked == null && root != null) setPicked(channels);
  const selection = client == null || channels.length === 0 ? null : channels.join();
  const [stored, setStored] = useState<TimeRange>();
  // A range that changes while the dialog is open changes what the delete takes.
  const { version } = SavedData.useRangesIn(selection == null ? undefined : stored);
  const source = SavedData.useLoaded(
    selection,
    async () => await loadSource(client!, channels, clock()),
    { version, refresh },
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
  const target =
    selection == null || !valid ? null : `${selection} ${SavedData.timeKey(timeRange)}`;
  const loss = SavedData.useLoaded(
    target,
    async () => await loadLoss(client!, channels, timeRange!),
    { version, refresh },
  );
  const taken = loss.value == null ? undefined : takenOf(loss.value, keepRanges);
  const size =
    taken == null || taken.size.isZero ? undefined : taken.size.toString("semantic");

  const held = source.value?.ranges ?? [];
  const drawn = useDrawnRanges(held.map(({ key }) => key)) ?? [];

  const asked = `${target} ${keepRanges}`;
  const [checking, setChecking] = useState<string>();
  const [stop, setStop] = useState<Stop>();
  // What stopped one delete says nothing of it once the user chose another.
  if (stop != null && stop.of !== asked) setStop(undefined);
  const stopped = stop?.of === asked ? stop : undefined;
  const check = useRef<AbortController>(null);
  // A delete that the user changes or leaves during its check must not go on.
  useEffect(() => () => check.current?.abort(), [asked]);

  const remove = (timeRange: TimeRange, size: string): void => {
    const name = root == null ? "" : Channel.nameChoices(root, channels);
    const failed = { message: "Failed to delete saved data", name };
    close();
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      try {
        await client.delete(channels, timeRange, { keepRanges });
      } catch (e) {
        // The Core checks permissions before it deletes anything.
        const description = AuthError.matches(e) ? undefined : PARTIAL;
        return handleError(e, { ...failed, description });
      }
      onDeleted?.();
      addStatus({
        variant: "success",
        name,
        message: `Deleted ${size} of saved data`,
      });
    }, failed);
  };

  /** Deletes what the user saw, or shows them what the delete takes now. */
  const handleDelete = async (): Promise<void> => {
    const shown = loss.value;
    if (client == null || timeRange == null || shown == null || size == null) return;
    check.current?.abort();
    const controller = new AbortController();
    check.current = controller;
    setChecking(asked);
    const askedSize = stopped?.askedSize === true;
    const res = await readLoss(client, channels, timeRange);
    setChecking(undefined);
    if (controller.signal.aborted) return;
    if ("error" in res) {
      const { description } = status.fromException(res.error, CHECK_FAILED);
      const failure = { variant: "error", message: CHECK_FAILED, description } as const;
      return setStop({ of: asked, status: failure, askedSize });
    }
    const now = takenOf(res.loss, keepRanges).size;
    const growth = growthOf(shown, res.loss, keepRanges);
    // New data can come in faster than the user reads, so its size asks only once.
    if (!now.isZero && (growth == null || (growth === "size" && askedSize)))
      return remove(timeRange, now.toString("semantic"));
    loss.update(res.loss);
    source.retry();
    if (growth == null) return setStop(undefined);
    setStop({
      of: asked,
      askedSize: askedSize || growth === "size",
      status: {
        variant: "warning",
        message: describeGrowth(growth, size),
        description: "Check it, then delete again. This cannot be undone.",
      },
    });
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
            {root != null && channels.length === 0 && (
              <SavedData.Blank>Select channels to see their saved data</SavedData.Blank>
            )}
            {source.error != null && saved == null && (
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
                revision={String(saved.size.valueOf())}
                failure={source.error != null || loss.value == null ? source : loss}
                sizes={new Map(held.map((r) => [r.key, r.size]))}
                timeRanges={valid ? [timeRange] : []}
                marks={MARKS}
                keepRanges={keepRanges}
                setsEnd={time.kind === "before"}
                focus={inRange ? range?.timeRange : params.timeRange}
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
          {stopped == null ? (
            <Text.Text level="small" color={9} className={CSS.BE(B, "permanent")}>
              This cannot be undone.
            </Text.Text>
          ) : (
            <Status.Summary level="small" center={false} {...stopped.status} />
          )}
        </Nav.Bar.Start>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status={checking === asked ? "loading" : "error"}
            disabled={!loss.current || size == null}
            onClick={({ detail }) => {
              // The second click of a double click can come after the check, and would
              // answer a question that the user has not read.
              if (detail <= 1) void handleDelete();
            }}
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
