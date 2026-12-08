// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log } from "@synnaxlabs/client";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import { id } from "@synnaxlabs/x";
import { act, screen } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { z } from "zod";

import { Log } from "@/feature/log";
import { client, renderLog } from "@/feature/log/toolbar/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { installMissingGPU } from "@/testutil";

const stateZ = z.looseObject({});

// The real worker needs a canvas. The log renders its empty content without one.
class WorkerStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "log";
  override schema = stateZ;
}

const REGISTRY = { [WorkerStub.TYPE]: WorkerStub };

// Reports lines that streamed in while the log is paused.
class StreamedWorker extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "log";
  override schema = stateZ;

  override afterUpdate(): void {
    if (this.state.empty === false) return;
    this.setState((s) => ({ ...s, empty: false, newLines: 3 }));
  }
}

const { Content } = Log.TABS[log.TYPE_RESOURCE_ID.type];

beforeAll(Content.preload);

describe("Log tab content", () => {
  it("asks for channels when the log has none", async () => {
    await renderLog(Content, { additionalRegistry: REGISTRY });
    expect(await screen.findByText("No channels configured")).toBeDefined();
    expect(screen.getByText("Configure channels")).toBeDefined();
  });

  it("waits for data when the log has a channel", async () => {
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await renderLog(Content, {
      additionalRegistry: REGISTRY,
      log: {
        channels: [log.channelEntryZ.parse({ channel: ch.key })],
      },
    });
    expect(await screen.findByText("No data received yet")).toBeDefined();
    expect(screen.queryByText("Configure channels")).toBeNull();
  });

  it("shows no count of new lines while paused", async () => {
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.STRING,
      virtual: true,
    });
    const { key, store } = await renderLog(Content, {
      additionalRegistry: { [StreamedWorker.TYPE]: StreamedWorker },
      log: { channels: [log.channelEntryZ.parse({ channel: ch.key })] },
    });
    act(() => {
      store.dispatch(Session.Log.setHold({ key, hold: true }));
    });
    expect(await screen.findByLabelText("Pause scrolling")).toBeDefined();
    await act(async () => {});
    expect(screen.queryByText(/new lines?$/)).toBeNull();
  });

  describe("when the canvas has no GPU", () => {
    installMissingGPU();

    it("shows a placeholder in place of the log", async () => {
      const InCanvas = () => (
        <Vis.Canvas>
          <Content />
        </Vis.Canvas>
      );
      await renderLog(InCanvas, { additionalRegistry: canvas.REGISTRY });
      expect(await screen.findByText("GPU required")).toBeDefined();
      expect(
        screen.getByText(
          "Logs need a GPU to render. Run the Console on a machine with a GPU.",
        ),
      ).toBeDefined();
      expect(screen.queryByText("No channels configured")).toBeNull();
    });
  });
});
