// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { log as clientLog } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import {
  box,
  type color as xcolor,
  type optional,
  type TimeRange,
  TimeSpan,
  type xy,
} from "@synnaxlabs/x";
import { type Dispatch, type SetStateAction, useEffect, useRef } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { Channel } from "@/channel";
import { Color } from "@/color";
import { log } from "@/log/aether";

// Formatting the entry cap takes seconds on a slow machine.
const COPY_TIMEOUT = TimeSpan.seconds(30);

export interface UseProps
  extends
    optional.Optional<
      Omit<
        z.input<typeof log.logStateZ>,
        | "channels"
        | "region"
        | "scrollPosition"
        | "scrollback"
        | "empty"
        | "scrolling"
        | "selectionStart"
        | "selectionEnd"
        | "channelNames"
        | "channelDataTypes"
        | "channelColors"
        | "position"
        | "thumb"
        | "dragProgress"
        | "range"
      >,
      "visible"
    >,
    Aether.ComponentProps {
  channels?: clientLog.ChannelEntry[];
  /** A range that the scrollbar shades. */
  range?: TimeRange;
  /** Controlled pause state. When set, the log pauses scrolling while true. */
  hold?: boolean;
  /** Called when the log pauses or resumes itself: a scroll up, a drag past the top,
   * or the H trigger pauses it, and a scroll back to the bottom resumes it. A change
   * of hold does not call it. Controlled callers must reflect the value back through
   * hold. */
  onHold?: (hold: boolean) => void;
  /** Where a log that mounts paused opens, as reported to onLeave. */
  position?: string;
  /** Called when the log unmounts, with the position of a paused view. A live log
   * reports an empty position. */
  onLeave?: (position: string) => void;
}

export type LogState = z.output<typeof log.logStateZ>;

export interface UseReturn {
  state: LogState;
  setState: Dispatch<SetStateAction<LogState>>;
  methods: {
    selection: () => Promise<log.Selection>;
    hold: (paused: boolean) => Promise<boolean>;
    wheel: (deltaY: number) => void;
    press: (position: xy.XY, shift: boolean) => void;
    drag: (position: xy.XY) => void;
    release: () => void;
    selectAll: () => void;
    clearSelection: () => void;
    seek: (time: string) => void;
    seekProgress: (progress: number) => void;
  };
}

export const use = ({
  aetherKey,
  font,
  visible = true,
  channelNamesHidden = false,
  timestampsHidden = false,
  timestampPrecision = 0,
  timeZone = "local",
  channels: rawChannels,
  color,
  telem,
  hold,
  onHold,
  position,
  onLeave,
  range,
}: UseProps): UseReturn => {
  const channels = rawChannels ?? [];
  const { data: retrievedChannels } = Channel.useResultMultiple({
    where: { key: { in: channels.map((e) => e.channel) } },
  });
  const names: Record<string, string> = {};
  if (retrievedChannels != null)
    for (const ch of retrievedChannels) names[String(ch.key)] = ch.name;
  const channelNames = names;
  const types: Record<string, string> = {};
  if (retrievedChannels != null)
    for (const ch of retrievedChannels) types[String(ch.key)] = String(ch.dataType);
  const channelDataTypes = types;
  const resolve = Color.useResolve();
  const channelColors: Record<string, xcolor.Color> = {};
  for (const e of channels) {
    const c = resolve(e.color);
    if (c != null) channelColors[String(e.channel)] = c;
  }

  const memoProps = useMemoDeepEqual({
    font,
    color,
    telem,
    visible,
    channelNamesHidden,
    timestampsHidden,
    timestampPrecision,
    timeZone,
    channelNames,
    channelDataTypes,
    channelColors,
    channels,
    range:
      range == null
        ? null
        : {
            start: range.start.valueOf().toString(),
            end: range.end.valueOf().toString(),
          },
  });

  // The worker alone pauses and resumes the view, so each change of scrolling it pushes
  // reports the hold. While a hold the caller set is on its way, pushes the worker sent
  // before it applied the hold are stale, so they wait for its reply.
  const scrollingRef = useRef(hold ?? false);
  const pushedRef = useRef(hold ?? false);
  const pendingRef = useRef(0);
  const reportHold = () => {
    if (pendingRef.current > 0 || pushedRef.current === scrollingRef.current) return;
    scrollingRef.current = pushedRef.current;
    onHold?.(pushedRef.current);
  };
  const handleAetherChange = ({ scrolling }: LogState) => {
    pushedRef.current = scrolling;
    reportHold();
  };

  const [, state, setState, methods] = Aether.use({
    aetherKey,
    type: log.Log.TYPE,
    schema: log.logStateZ,
    methods: log.methodsZ,
    invokeTimeout: COPY_TIMEOUT,
    initialState: {
      empty: true,
      region: box.ZERO,
      scrolling: hold ?? false,
      position,
      ...memoProps,
    },
    onAetherChange: handleAetherChange,
  });

  useEffect(() => {
    setState((s) => ({ ...s, ...memoProps }));
  }, [memoProps, setState]);

  // A hold the caller sets does not report back to the caller. A reply that times out
  // also ends the wait: the worker applies its calls in order, and its next push
  // reports its state. Only the reply to the newest hold of a mounted log reports.
  useEffect(() => {
    if (hold == null || hold === scrollingRef.current) return;
    scrollingRef.current = hold;
    pendingRef.current++;
    let current = true;
    const settle = () => {
      pendingRef.current--;
      if (current) reportHold();
    };
    void methods.hold(hold).then(settle, settle);
    return () => {
      current = false;
    };
  }, [hold, methods]);

  const stateRef = useSyncedRef(state);
  const onLeaveRef = useSyncedRef(onLeave);
  useEffect(
    () => () => onLeaveRef.current?.(stateRef.current.position),
    [onLeaveRef, stateRef],
  );

  return { state, setState, methods };
};
