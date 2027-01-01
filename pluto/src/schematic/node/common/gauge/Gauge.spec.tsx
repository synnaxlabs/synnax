// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { fireEvent, type RenderResult } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { renderNode } from "@/schematic/node/fieldtest";
import { Gauge } from "@/schematic/node/general/gauge";
import { Scale } from "@/schematic/node/general/scale";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Gauge as VisGauge } from "@/vis/gauge";
import { gauge } from "@/vis/gauge/aether";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const NODE = { nodeKey: "n1", selected: true, name: "", onNameChange: vi.fn() };

describe("Gauge", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: gauge.REGISTRY,
      renderContext: canvasTest.record(),
      telemFactories: [],
    });
  });

  const renderScale = (config: Partial<schematic.ScaleNodeConfig> = {}) => {
    const onConfigChange = vi.fn();
    const result = renderNode(
      wrapper,
      <div data-id="n1">
        <Scale.spec.Node
          {...NODE}
          onConfigChange={onConfigChange}
          config={schematic.scaleNodeConfigZ.parse({ variant: "scale", ...config })}
        />
      </div>,
    );
    return { ...result, onConfigChange };
  };

  const renderGauge = (config: Partial<schematic.GaugeNodeConfig> = {}) =>
    renderNode(
      wrapper,
      <div data-id="n1">
        <Gauge.spec.Node
          {...NODE}
          onConfigChange={vi.fn()}
          config={schematic.gaugeNodeConfigZ.parse({ variant: "gauge", ...config })}
        />
      </div>,
    );

  const rotateButton = ({ container }: RenderResult): Element | null =>
    container.querySelector(`.${CSS.BE("grid", "rotate")}`);

  const body = ({ container }: RenderResult): HTMLElement => {
    const el = container.querySelector<HTMLElement>(`.${CSS.B("symbol-primitive")}`);
    if (el == null) throw new Error("no body");
    return el;
  };

  it("should take the room that the gauge draws in", () => {
    const { width, height } = VisGauge.dimensionsOf({
      track: { variant: "round", shape: "half" },
      size: "huge",
      scale: { bands: [], smooth: false },
    });
    const { style } = body(renderGauge({ shape: "half", size: "huge" }));
    expect(style.width).toBe(`${width}px`);
    expect(style.height).toBe(`${height}px`);
  });

  it("should not turn a gauge", () => {
    expect(rotateButton(renderGauge())).toBeNull();
  });

  it.each([
    ["top", "right"],
    ["right", "top"],
  ] as const)("should turn a scale from %s to %s", (orientation, next) => {
    const result = renderScale({ orientation });
    const button = rotateButton(result);
    if (button == null) throw new Error("no rotate button");
    fireEvent.click(button);
    expect(result.onConfigChange).toHaveBeenLastCalledWith({ orientation: next });
  });

  it("should say when its target is deleted, and stay live", async () => {
    const [{ key: channel }, { key: targetChannel }] = await client.channels.create(
      ["value", "target"].map((name) => ({
        name: `${name}_${id.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      })),
    );
    await client.channels.delete(targetChannel);
    const { findAllByRole } = renderGauge({ channel, targetChannel });
    expect(await findAllByRole("img", { name: "Deleted channel" })).toHaveLength(1);
  });
});
