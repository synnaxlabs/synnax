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
import type { FC, PropsWithChildren } from "react";
import { vi } from "vitest";

import type { aether } from "@/aether/aether";
import { CSS } from "@/css";
import type { Node } from "@/schematic/node/spec";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

const NODE_KEY = "f1";

/** @returns a wrapper that renders a field symbol with registry and test telemetry. */
export const createFieldWrapper = (
  registry: aether.ComponentRegistry,
): FC<PropsWithChildren> =>
  createSynnaxWrapper({
    client: null,
    additionalRegistry: registry,
    telemFactories: [new telemTest.TestFactory()],
    renderContext: canvasTest.record(),
  });

/** renderField renders the unselected node of a field symbol inside wrapper. */
export const renderField = <C extends object>(
  Wrapper: FC<PropsWithChildren>,
  Field: Node<C>,
  config: C,
): RenderResult =>
  render(
    <Wrapper>
      <ReactFlowProvider>
        <Haul.Provider>
          <Field
            nodeKey={NODE_KEY}
            selected={false}
            onConfigChange={vi.fn()}
            config={config}
          />
        </Haul.Provider>
      </ReactFlowProvider>
    </Wrapper>,
  );

/** @returns the tag of the readout value that a field symbol renders. */
export const readoutTag = async <C extends object>(
  Wrapper: FC<PropsWithChildren>,
  Field: Node<C>,
  config: C,
): Promise<string | undefined> => {
  let result: RenderResult | undefined;
  await act(async () => {
    result = renderField(Wrapper, Field, config);
  });
  return result?.container.querySelector(`.${CSS.BE("symbol-field", "readout-value")}`)
    ?.tagName;
};
