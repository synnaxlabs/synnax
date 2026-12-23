// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Lens } from "@/schematic/lens";
import { Node } from "@/schematic/node";
import { renderNode } from "@/schematic/node/fieldtest";
import { createChannelTelem } from "@/schematic/node/testutil";
import { controlTest } from "@/telem/control/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { gauge } from "@/vis/gauge/aether";
import { input } from "@/vis/input/aether";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const KEY = "n1";
const COMMAND: channel.Key = 7;
const STATE: channel.Key = 5;
const NO_DATA: channel.Key = 6;

const REGISTRY = {
  ...button.REGISTRY,
  ...gauge.REGISTRY,
  ...input.REGISTRY,
  ...scale.REGISTRY,
  ...setpoint.REGISTRY,
  ...stateIndicator.REGISTRY,
  ...stringValue.REGISTRY,
  ...value.REGISTRY,
  ...controlTest.createRegistry(),
};

const Probe = (): ReactElement => (
  <output data-testid="faded">{String(Lens.useFaded(KEY))}</output>
);

// Tells whether a node draws faded once a sample arrives on STATE and it has had time
// to rest.
const isFaded = async (
  lens: Lens.Key,
  variant: Node.Variant,
  config: Record<string, unknown>,
): Promise<boolean> => {
  const { Node: Symbol } = Node.resolveSpec(variant);
  const { factory, sources, textSources } = createChannelTelem();
  const Synnax = createSynnaxWrapper({
    client: null,
    additionalRegistry: REGISTRY,
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Synnax>
      <Lens.Provider lens={lens}>
        {children}
        <Probe />
      </Lens.Provider>
    </Synnax>
  );
  const { getByTestId } = renderNode(
    Wrapper,
    <Symbol
      nodeKey={KEY}
      selected={false}
      name=""
      onNameChange={vi.fn()}
      onConfigChange={vi.fn()}
      config={schematic.nodeConfigZ.parse({ variant, ...config })}
    />,
  );
  // Lets the node connect to its sources before the sample.
  await act(async () => await sleep.sleep(TimeSpan.milliseconds(100)));
  await act(async () => {
    sources.get(STATE)?.setValue(40);
    textSources.get(STATE)?.setValue("Chilldown");
    await sleep.sleep(TimeSpan.milliseconds(1500));
  });
  return getByTestId("faded").textContent === "true";
};

describe("Node lens facts", () => {
  describe.each<Node.Variant>(["button", "input", "setpoint", "select"])(
    "%s under the controls lens",
    (variant) => {
      it("should stay bright with a command channel", async () => {
        expect(await isFaded("controls", variant, { commandChannel: COMMAND })).toBe(
          false,
        );
      });
      it("should fade with no command channel", async () => {
        expect(await isFaded("controls", variant, {})).toBe(true);
      });
    },
  );

  describe.each<Node.Variant>(["input", "setpoint", "select"])(
    "a disabled %s under the controls lens",
    (variant) => {
      const disabled = { commandChannel: COMMAND, disabled: true };
      it("should fade", async () => {
        expect(await isFaded("controls", variant, disabled)).toBe(true);
      });
      it("should stay bright while it shows a reading", async () => {
        expect(
          await isFaded("controls", variant, { ...disabled, stateChannel: STATE }),
        ).toBe(false);
      });
    },
  );

  it.each<[Node.Variant, Lens.Key, boolean]>([
    ["gauge", "controls", false],
    ["gauge", "active", true],
    ["scale", "controls", false],
    ["scale", "active", true],
    ["tank", "controls", true],
    ["tank", "active", true],
  ])("should tell a live %s from the %s lens", async (variant, lens, faded) => {
    expect(await isFaded(lens, variant, { channel: STATE })).toBe(faded);
  });

  it.each<Node.Variant>(["gauge", "scale", "tank"])(
    "should keep a %s with no data bright under the active lens",
    async (variant) => {
      expect(await isFaded("active", variant, { channel: NO_DATA })).toBe(false);
    },
  );
});
