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

import { CSS } from "@/css";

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
