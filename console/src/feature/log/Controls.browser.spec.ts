// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log } from "@synnaxlabs/client";
import { aether } from "@synnaxlabs/pluto/ether";
import { id } from "@synnaxlabs/x";
import { act, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Log } from "@/feature/log";
import { client, renderLog } from "@/feature/log/toolbar/testutil";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { Session } from "@/session";

const stateZ = z.looseObject({});

// The real worker needs a canvas. This one reports whether lines arrived unseen.
const createWorker = (unseen: boolean): aether.ComponentRegistry => {
  class Worker extends aether.Leaf<typeof stateZ> {
    static readonly TYPE = "log";
    override schema = stateZ;

    override afterUpdate(): void {
      if (this.state.empty === false && this.state.unseen === unseen) return;
      this.setState((s) => ({ ...s, empty: false, unseen }));
    }
  }
  return { [Worker.TYPE]: Worker, ...POINTER_REGISTRY };
};

const { Content } = Log.TABS[log.TYPE_RESOURCE_ID.type];

await Content.preload();

const renderControls = async (unseen: boolean) => {
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.STRING,
    virtual: true,
  });
  return await renderLog(inPointer(Content), {
    additionalRegistry: createWorker(unseen),
    log: {
      channels: [log.channelEntryZ.parse({ channel: ch.key })],
    },
  });
};

const DOT = "New lines";

describe("log/Controls", () => {
  it("should show a dot when lines arrive while the log is paused", async () => {
    const { key, store } = await renderControls(true);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    expect(await screen.findByLabelText(DOT)).toBeDefined();
  });

  it("should show no dot when no lines arrived", async () => {
    const { key, store } = await renderControls(false);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText("Pause scrolling");
    await act(async () => {});
    expect(screen.queryByLabelText(DOT)).toBeNull();
  });

  it("should clear the dot when the log resumes", async () => {
    const { key, store } = await renderControls(true);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText(DOT);
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: false }));
    });
    expect(screen.queryByLabelText(DOT)).toBeNull();
  });

  it("should keep the button the same width when paused with the dot", async () => {
    const { key, store } = await renderControls(true);
    const rect = (): DOMRect =>
      screen.getByLabelText("Pause scrolling").getBoundingClientRect();
    await screen.findByLabelText("Pause scrolling");
    const playing = rect();
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    await screen.findByLabelText(DOT);
    const paused = rect();
    expect(paused.width).toBe(playing.width);
    expect(paused.height).toBe(playing.height);
  });
});
