// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { createTestClient, testClientParams } from "@synnaxlabs/client/testutil";
import { DataType, id, TimeRange } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { assert, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { control } from "@/telem/control/aether";
import { TelemTest } from "@/telem/testutil";
import { renderAether } from "@/testutil/internal";
import { Button } from "@/vis/button";
import { button } from "@/vis/button/aether";

// Mounts the Aether Button under the real provider stack with a registered test sink.
// Handlers are called directly on the typed `h.component`, and the writes they make are
// asserted against the test sink.
const setup = (mode?: button.Mode) => {
  const sink = telemTest.sink<boolean>();
  const h = renderAether(button.Button, {
    state: button.buttonStateZ.parse({
      sink: telemTest.booleanSinkSpec(sink),
      ...(mode != null ? { mode } : {}),
    }),
  });
  return { h, sink };
};

const client = createTestClient();
const POLL = { timeout: 5000 };

const createIndexed = async (): Promise<channel.Channel> => {
  const index = await client.channels.create({
    name: `button_index_${id.create()}`,
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });
  return await client.channels.create({
    name: `button_data_${id.create()}`,
    dataType: DataType.FLOAT32,
    index: index.key,
  });
};

const valuesOf = async (key: channel.Key): Promise<number[]> =>
  Array.from(await client.read(TimeRange.MAX, key), Number);

// Mounts a momentary Button under a Controller on the test cluster, with the boolean
// command pipeline that schematic buttons use.
const setupControlled = async () => {
  const ch = await createIndexed();
  const sink = telem.sinkPipeline("boolean", {
    connections: [{ from: "setpoint", to: "setter" }],
    segments: {
      setter: control.setChannelValue({ channel: ch.key }),
      setpoint: telem.setpoint({ truthy: 1, falsy: 0 }),
    },
    inlet: "setpoint",
  });
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: testClientParams() },
    telem: { factories: [new telem.TransformerFactory()] },
    registry: {
      [control.Controller.TYPE]: control.Controller,
      [button.Button.TYPE]: button.Button,
    },
    children: {
      controller: {
        type: control.Controller.TYPE,
        state: control.controllerStateZ.parse({ name: "Valve Controller" }),
        children: {
          button: {
            type: button.Button.TYPE,
            state: button.buttonStateZ.parse({ sink, mode: "momentary" }),
          },
        },
      },
    },
  });
  const controller = h.child<control.Controller>("controller");
  const btn = controller.getChild<button.Button>("button");
  assert(controller.client != null && btn != null);
  await controller.client.connect();
  controller.acquire();
  await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
  return { ch, controller, btn };
};

describe("button/aether/Button", () => {
  describe("schema", () => {
    it("should default to fire mode", () => {
      expect(button.buttonStateZ.parse({}).mode).toBe("fire");
    });

    it("should accept a mode override", () => {
      expect(button.buttonStateZ.parse({ mode: "pulse" }).mode).toBe("pulse");
    });
  });

  describe("fire mode", () => {
    it("should write true on mouse up", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseUp();
      expect(sink.values).toEqual([true]);
    });

    it("should do nothing on mouse down", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      expect(sink.values).toEqual([]);
    });

    it("should write a single true across a full press", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([true]);
    });
  });

  describe("momentary mode", () => {
    it("should write true on mouse down", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      expect(sink.values).toEqual([true]);
    });

    it("should write false on mouse up", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseUp();
      expect(sink.values).toEqual([false]);
    });

    it("should write true then false across a full press", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([true, false]);
    });
  });

  describe("pulse mode", () => {
    it("should write true then false on mouse down", () => {
      const { h, sink } = setup("pulse");
      h.component.onMouseDown();
      expect(sink.values).toEqual([true, false]);
    });

    it("should do nothing on mouse up", () => {
      const { h, sink } = setup("pulse");
      h.component.onMouseUp();
      expect(sink.values).toEqual([]);
    });
  });

  describe("momentary mode under a controller", { timeout: 30_000 }, () => {
    it("should write the release value before the controller releases control", async () => {
      const { ch, controller, btn } = await setupControlled();
      btn.onMouseDown();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1]);
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
    });

    it("should not take control back at a mouse up after the release", async () => {
      const { ch, controller, btn } = await setupControlled();
      btn.onMouseDown();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1]);
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      btn.onMouseUp();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
      expect(controller.state.status).toEqual("released");
    });

    it("should write the release value at mouse up while control is held", async () => {
      const { ch, controller, btn } = await setupControlled();
      btn.onMouseDown();
      btn.onMouseUp();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
      expect(controller.state.status).toEqual("acquired");
    });
  });

  describe("mode changes", () => {
    it("should apply a new mode after a state update", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      expect(sink.values).toEqual([]);
      h.setState((p) => ({ ...p, mode: "momentary" }));
      h.component.onMouseDown();
      expect(sink.values).toEqual([true]);
    });
  });

  describe("afterDelete", () => {
    it("should clean up the sink", () => {
      const { h, sink } = setup("fire");
      const cleanupSpy = vi.spyOn(sink, "cleanup");
      h.unmount();
      expect(cleanupSpy).toHaveBeenCalled();
    });
  });

  // The Aether Button carries the behavior above; Button.use is a thin React
  // adapter over its RPC methods. These tests cover only that adapter wiring.
  describe("Button.use (React adapter)", () => {
    const TestWrapper = TelemTest.createTestWrapper({ registry: button.REGISTRY });

    it("should expose handlers with onClick aliasing mouse up", () => {
      const { result } = renderHook(
        () =>
          Button.use({
            aetherKey: "btn",
            sink: telem.noopBooleanSinkSpec,
            mode: "fire",
          }),
        { wrapper: TestWrapper },
      );
      expect(result.current.onMouseDown).toBeDefined();
      expect(result.current.onMouseUp).toBeDefined();
      expect(result.current.onClick).toBe(result.current.onMouseUp);
    });
  });
});
