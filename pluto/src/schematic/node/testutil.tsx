// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { act, render, type RenderResult } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { vi } from "vitest";

import { CSS } from "@/css";
import { Enumeration } from "@/enumeration";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";

/** Gives the forms below it a create prompt that never opens. */
export const CreatePromptStub = ({ children }: PropsWithChildren): ReactElement => (
  <Enumeration.CreatePromptProvider value={vi.fn()}>
    {children}
  </Enumeration.CreatePromptProvider>
);

/** Renders node in React Flow and a haul provider, below Wrapper. */
export const renderNode = (
  Wrapper: FC<PropsWithChildren>,
  node: ReactElement,
): RenderResult =>
  render(
    <Wrapper>
      <ReactFlowProvider>
        <Haul.Provider>{node}</Haul.Provider>
      </ReactFlowProvider>
    </Wrapper>,
  );

/** @returns the tag of the readout value that the field node renders. */
export const readoutTag = async (
  Wrapper: FC<PropsWithChildren>,
  node: ReactElement,
): Promise<string | undefined> => {
  let result: RenderResult | undefined;
  await act(async () => {
    result = renderNode(Wrapper, node);
  });
  return result?.container.querySelector(`.${CSS.BE("symbol-field", "readout-value")}`)
    ?.tagName;
};

const CHANNEL_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;
const CHANNEL_TEXT_TYPE = telem.streamChannelStringValue({ channel: 0 }).type;

/**
 * @returns a telem factory that stands in for the Core and the schematic controller. It
 * replaces the remote factory. Each channel reads its value in values, or no data, from
 * one test source kept in sources, which every reader of the channel shares. A text
 * channel does the same with texts and textSources. Each command sink is a test sink
 * kept in sinks. All are by channel.
 */
export const createChannelTelem = (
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
      if (spec.type === CHANNEL_TEXT_TYPE) {
        const source =
          textSources.get(channel) ?? telemTest.source(texts[channel] ?? "");
        textSources.set(channel, source);
        return source;
      }
      if (spec.type !== CHANNEL_VALUE_TYPE) return null;
      let source = sources.get(channel);
      if (source == null) {
        source = telemTest.source(channel in values ? values[channel] : NaN);
        sources.set(channel, source);
      }
      return source;
    },
  };
  return { sources, textSources, sinks, factory };
};

type ResizeHandler = (e: unknown, d: { width: number; height: number }) => void;

/** resizeHandlers holds the resize callback of each NodeResizeControl that renders. */
export const resizeHandlers: ResizeHandler[] = [];

/**
 * @returns React Flow with a NodeResizeControl that keeps its resize callback in
 * resizeHandlers. React Flow resizes a node by pointer drags that jsdom cannot run, so
 * a spec calls the callback. Pass it the importOriginal of a vi.mock factory.
 */
export const mockResizeControl = async (
  importOriginal: () => Promise<Record<string, unknown>>,
): Promise<Record<string, unknown>> => ({
  ...(await importOriginal()),
  NodeResizeControl: ({ onResize }: { onResize: ResizeHandler }) => {
    resizeHandlers.push(onResize);
    return null;
  },
});
