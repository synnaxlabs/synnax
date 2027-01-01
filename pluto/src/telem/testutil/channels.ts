// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { SyntheticCore } from "@synnaxlabs/client/testutil";
import {
  bounds,
  MultiSeries,
  Rate,
  TimeRange,
  TimeSpan,
  TimeStamp,
  unit,
} from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";

const CHANNEL_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;
const CHANNEL_TEXT_TYPE = telem.streamChannelStringValue({ channel: 0 }).type;
const CHANNEL_SAMPLE_TYPE = telem.streamChannelSample({ channel: 0 }).type;
const CHANNEL_POINTS_TYPE = telem.channelPoints({
  channel: 0,
  window: { variant: "dynamic" },
  aggregation: "average",
}).type;

/** @returns a factory that reads psi, recorded in bar as float32, on each channel. */
export const createBarFactory = (psi: number): telem.Factory => {
  const now = TimeStamp.now();
  const start = now.sub(TimeSpan.SECOND);
  const core = new SyntheticCore({ rate: Rate.hz(10), start, now });
  const [{ key: channel }] = core.data;
  core.setUnit(channel, "bar");
  const [newest] = core.readLatest([channel], 1).get(channel).series;
  const bar = unit.Conversion.between("psi", "bar")?.value(psi) ?? NaN;
  core.rewrite(channel, TimeRange.MAX, bar - Number(newest.at(-1)));
  const remote = telemTest.createRemoteFactory(core);
  return {
    type: remote.type,
    create: ({ props, ...spec }, options) =>
      remote.create({ ...spec, props: { ...props, channel } }, options),
  };
};

// A reader of a channel hears of the sample that the channel already has soon after it
// subscribes.
const arrive = <V>(source: telemTest.TestSource<V>, value: V | undefined): void => {
  if (value != null) queueMicrotask(() => source.setValue(source.value().data));
};

/**
 * @returns a telem factory that stands in for the Core and the controller. It
 * replaces the remote factory. Each channel reads its value in values, or no data, from
 * one test source kept in sources, which every reader of the channel shares. A text
 * channel does the same with texts and textSources. Each command sink is a test sink
 * kept in sinks. All are by channel. A read of the points of a channel finds none.
 */
export const createChannels = (
  values: Record<number, number> = {},
  texts: Record<number, string> = {},
) => {
  const sources = new Map<number, telemTest.TestSource<number>>();
  const textSources = new Map<number, telemTest.TestSource<string>>();
  const sinks = new Map<number, telemTest.TestSink<number>>();
  const factory: telem.Factory = {
    type: "remote",
    create: (spec) => {
      const channel = Number(spec.props.channel);
      if (spec.type === control.SetChannelValue.TYPE) {
        const sink = telemTest.sink<number>();
        sinks.set(channel, sink);
        return sink;
      }
      const isSample = spec.type === CHANNEL_SAMPLE_TYPE;
      if (spec.type === CHANNEL_TEXT_TYPE || (isSample && channel in texts)) {
        const source =
          textSources.get(channel) ?? telemTest.source(texts[channel] ?? "");
        textSources.set(channel, source);
        arrive(source, texts[channel]);
        return source;
      }
      if (spec.type === CHANNEL_POINTS_TYPE)
        return telemTest.source<[bounds.Bounds, MultiSeries]>([
          bounds.construct(0, 0),
          new MultiSeries([]),
        ]);
      if (spec.type !== CHANNEL_VALUE_TYPE && !isSample) return null;
      const source = sources.get(channel) ?? telemTest.source(values[channel] ?? NaN);
      sources.set(channel, source);
      arrive(source, values[channel]);
      return source;
    },
  };
  return { sources, textSources, sinks, factory };
};
