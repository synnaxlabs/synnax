// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type framer } from "@synnaxlabs/client";
import { createTestClient, testClientParams } from "@synnaxlabs/client/testutil";
import { StreamClosed } from "@synnaxlabs/freighter";
import { DataType, id } from "@synnaxlabs/x";
import { assert, describe, expect, it } from "vitest";

import type { aether } from "@/aether/aether";
import { control } from "@/telem/control/aether";
import { renderAether } from "@/testutil/internal";

const client = createTestClient();
const KEY = "controller-1";
const POLL = { timeout: 5000 };

describe("Check: a release of a channel", { timeout: 30_000 }, () => {
  it("should not take control when the link dies during the release", async () => {
    const index = await client.channels.create({
      name: `release_index_${id.create()}`,
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    });
    const valve: channel.Channel = await client.channels.create({
      name: `release_valve_${id.create()}`,
      dataType: DataType.FLOAT32,
      index: index.key,
    });
    let opened = 0;
    // The first writer loses its link when the release reaches it.
    const openWriter: control.OpenWriter = async (mounted, config) => {
      opened += 1;
      const lost = opened === 1;
      const w = await mounted.openWriter(config);
      return Object.assign(Object.create(w) as framer.Writer, {
        setAuthority: async (value: Map<channel.Key, number>) => {
          if (lost) throw new StreamClosed();
          await w.setAuthority(value);
        },
        close: async () => await w.close(),
      });
    };
    const registry: aether.ComponentRegistry = {
      [control.Controller.TYPE]: class extends control.Controller {
        constructor(props: aether.ComponentConstructorProps) {
          super(props, openWriter);
        }
      },
    };
    const h = renderAether(control.Colors, {
      state: {},
      synnax: { props: testClientParams() },
      registry,
      children: {
        [KEY]: {
          type: control.Controller.TYPE,
          state: control.controllerStateZ.parse({ name: "Valves" }),
        },
      },
    });
    const controller = h.child<control.Controller>(KEY);
    assert(controller.client != null);
    await controller.client.connect();
    controller.create(control.setChannelValue({ channel: valve.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    await controller.releaseAuthority([valve.key]);
    const after = { opened, status: controller.state.status };
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    // The Core ended the only writer, so the controller holds none of its channels.
    expect(after).toEqual({ opened: 1, status: "failed" });
  });
});
