// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { act, type RenderResult, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Node } from "@/schematic/node";
import { renderNode } from "@/schematic/node/fieldtest";
import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { gauge } from "@/vis/gauge/aether";
import { input } from "@/vis/input/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

const CHANNEL: channel.Key = 7;

const REGISTRY = {
  ...button.REGISTRY,
  ...gauge.REGISTRY,
  ...input.REGISTRY,
  ...scale.REGISTRY,
  ...setpoint.REGISTRY,
  ...stateIndicator.REGISTRY,
  ...stringValue.REGISTRY,
  ...symbolNode.REGISTRY,
  ...value.REGISTRY,
};

const Reports = (): ReactElement => (
  <output data-testid="unset">
    {[...Problem.useReports()]
      .filter(([, { unset }]) => unset)
      .map(([key, { name }]) => `${key}: ${name}`)
      .join()}
  </output>
);

const render = async (
  variant: Node.Variant,
  config: Record<string, unknown> = {},
): Promise<RenderResult> => {
  const { Node: Symbol } = Node.resolveSpec(variant);
  const Synnax = createSynnaxWrapper({
    client: null,
    additionalRegistry: REGISTRY,
    telemFactories: [TelemTest.createChannels().factory],
    renderContext: canvasTest.record(),
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Synnax>
      <Problem.Provider visible editable={false}>
        {children}
        <Reports />
      </Problem.Provider>
    </Synnax>
  );
  const result = renderNode(
    Wrapper,
    <Symbol
      nodeKey="n1"
      selected={false}
      name="N1"
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.nodeConfigZ.parse({ variant, ...config })}
    />,
  );
  await act(async () => {});
  return result;
};

const badges = ({ queryAllByRole }: RenderResult): HTMLElement[] =>
  queryAllByRole("img", { name: "No channel set" });

describe("Node with no channel", () => {
  it.each<[Node.Variant, string]>([
    ["button", "commandChannel"],
    ["input", "commandChannel"],
    ["setpoint", "commandChannel"],
    ["select", "commandChannel"],
    ["gauge", "channel"],
    ["scale", "channel"],
  ])("should show on a %s until it has a channel", async (variant, field) => {
    const without = await render(variant);
    expect(badges(without)).toHaveLength(1);
    await waitFor(
      () => expect(without.getByTestId("unset").textContent).toBe("n1: N1"),
      { timeout: 5000 },
    );
    without.unmount();
    expect(badges(await render(variant, { [field]: CHANNEL }))).toHaveLength(0);
  });

  it.each<Node.Variant>(["input", "setpoint", "select"])(
    "should not show on a %s that a person disabled",
    async (variant) =>
      expect(badges(await render(variant, { disabled: true }))).toHaveLength(0),
  );

  it.each<[Node.Variant, Record<string, unknown>]>([
    ["readout", {}],
    ["tank", {}],
    ["symbol", { spec: { type: "builtin", name: "valve" } }],
    ["symbol", { spec: { type: "builtin", name: "switch" } }],
  ])("should not show on a %s %j", async (variant, config) =>
    expect(badges(await render(variant, config))).toHaveLength(0),
  );
});
