// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, MultiSeries } from "@synnaxlabs/x";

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
