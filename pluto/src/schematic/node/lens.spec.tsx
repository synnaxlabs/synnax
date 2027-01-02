// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Lens } from "@/schematic/lens";
import { fakeRest, settleAfter } from "@/schematic/lens/testutil";
import { Node } from "@/schematic/node";
import { renderNode } from "@/schematic/node/fieldtest";
import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { gauge } from "@/vis/gauge/aether";
import { input } from "@/vis/input/aether";
import { level } from "@/vis/level/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const KEY = "n1";
const COMMAND: channel.Key = 7;
const STATE: channel.Key = 5;
const NO_DATA: channel.Key = 6;

const REGISTRY = {
  ...bandStrip.REGISTRY,
  ...button.REGISTRY,
  ...gauge.REGISTRY,
  ...input.REGISTRY,
  ...level.REGISTRY,
  ...setpoint.REGISTRY,
  ...stateIndicator.REGISTRY,
  ...stringValue.REGISTRY,
  ...value.REGISTRY,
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
  const { factory, sources, textSources } = TelemTest.createChannels();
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
    <div className="react-flow__node">
      <Symbol
        nodeKey={KEY}
        selected={false}
        name=""
        onNameChange={vi.fn()}
        onConfigChange={vi.fn()}
        config={schematic.nodeConfigZ.parse({ variant, ...config })}
      />
    </div>,
  );
  const channels = [config.channel, config.stateChannel].filter(
    (key): key is channel.Key => typeof key === "number",
  );
  await waitFor(() => {
    for (const key of channels)
      expect(sources.has(key) || textSources.has(key)).toBe(true);
  });
  await settleAfter(() => {
    sources.get(STATE)?.setValue(40);
    textSources.get(STATE)?.setValue("Chilldown");
  });
  return getByTestId("faded").textContent === "true";
};

describe("Node lens facts", () => {
  fakeRest();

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

  it.each<[string, Lens.Key, object, boolean]>([
    ["readout", "controls", { readoutVisible: true }, false],
    ["readout", "active", { readoutVisible: true }, true],
    ["scale", "controls", { scaleVisible: true }, false],
    ["scale", "active", { scaleVisible: true }, true],
  ])(
    "should tell a live tank that shows its %s from the %s lens",
    async (_, lens, shown, faded) => {
      expect(await isFaded(lens, "tank", { channel: STATE, ...shown })).toBe(faded);
    },
  );

  const high = { key: "high", threshold: 30, color: "#ff0000", flashing: false };
  const redline = { bands: [{ ...high, normal: false }], smooth: false };

  it.each<[string, Node.Variant, object]>([
    ["a gauge", "gauge", {}],
    ["a scale", "scale", {}],
    ["the readout of a tank", "tank", { readoutVisible: true }],
    ["the scale of a tank", "tank", { scaleVisible: true }],
  ])(
    "should keep %s out of its limits bright under the active lens",
    async (_, variant, shown) => {
      const config = { channel: STATE, redline, ...shown };
      expect(await isFaded("active", variant, config)).toBe(false);
    },
  );

  it("should fade a tank out of limits that it does not show", async () => {
    expect(await isFaded("active", "tank", { channel: STATE, redline })).toBe(true);
  });
});
