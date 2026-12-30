// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log as clientLog, text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight, renderThemed } from "@synnaxlabs/lyra/styletest";
import { id, uuid } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, Suspense } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { DRAG_HANDLE, DragSource } from "@/channel/testutil";
import { Log } from "@/log";
import { log } from "@/log/aether";
import { aetherTest, createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const DRAG = { dataTransfer: new DataTransfer() };

describe("Log", () => {
  let wrapper: FC<PropsWithChildren>;
  let recorder: aetherTest.Recorded<typeof log.logStateZ>;
  beforeEach(async () => {
    recorder = aetherTest.createRecorder(log.Log.TYPE, log.logStateZ);
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: recorder.registry,
      renderContext: canvasTest.record(),
    });
    wrapper = ({ children }) => (
      <Synnax>
        <Haul.Provider>{children}</Haul.Provider>
      </Synnax>
    );
  });

  const renderKey = async (key: clientLog.Key) =>
    await act(async () => {
      render(
        <Suspense>
          <Log.Suspended logKey={key}>
            <Log.Log />
          </Log.Suspended>
        </Suspense>,
        { wrapper },
      );
    });

  it("should send the stored display settings to the log", async () => {
    const project = await client.projects.create({ name: `log_${uuid.create()}` });
    const created = await client.logs.create({
      project: project.key,
      name: "display",
      timestampsHidden: true,
      channelNamesHidden: true,
      timestampPrecision: 2,
    });
    await renderKey(created.key);
    await waitFor(() =>
      expect(recorder.last()).toMatchObject({
        timestampsHidden: true,
        channelNamesHidden: true,
        timestampPrecision: 2,
        channels: [],
      }),
    );
  });

  it("should draw its lines in its text style and follow an edit of it", async () => {
    const project = await client.projects.create({ name: `log_${uuid.create()}` });
    const style = await client.textStyles.create({
      name: `log_${uuid.create()}`,
      size: 20,
      weight: 600,
    });
    const created = await client.logs.create({
      project: project.key,
      name: "styled",
      textStyle: { type: "named", key: style.key },
    });
    await renderKey(created.key);
    await waitFor(() =>
      expect(recorder.last()?.look).toEqual({ size: 20, weight: 600 }),
    );
    await act(
      async () =>
        await client.textStyles.dispatch(
          style.key,
          text.set({ path: ["size"], value: 31 }),
        ),
    );
    await waitFor(() =>
      expect(recorder.last()?.look).toEqual({ size: 31, weight: 600 }),
    );
  });

  describe("channel drop", () => {
    const renderLog = async (
      editable: boolean,
      held = false,
      dataType: DataType = DataType.STRING,
    ) => {
      const project = await client.projects.create({ name: `log_${uuid.create()}` });
      const ch = await client.channels.create({
        name: id.create(),
        dataType,
        virtual: true,
      });
      const created = await client.logs.create({
        project: project.key,
        name: "drop",
        channels: held ? [clientLog.channelEntryZ.parse({ channel: ch.key })] : [],
      });
      const Wrapper = wrapper;
      await renderThemed(
        <Wrapper>
          <Suspense>
            <DragSource channelKey={ch.key} />
            <Log.Suspended logKey={created.key}>
              <Log.Log editable={editable} />
            </Log.Suspended>
          </Suspense>
        </Wrapper>,
      );
      const area = await screen.findByRole("log");
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE), DRAG);
      return { key: created.key, channel: ch.key, area };
    };

    const dropChannel = async (editable: boolean, held = false) => {
      const rendered = await renderLog(editable, held);
      fireEvent.drop(rendered.area, DRAG);
      return rendered;
    };

    it("should highlight the log during a channel drag and strongly under it", async () => {
      const { area } = await renderLog(true);
      expect(dropHighlight(area)).toBe("light");
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("strong");
    });

    it("should not highlight a log that is not editable", async () => {
      const { area } = await renderLog(false);
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("none");
    });

    it("should not highlight the log for a drag of a channel it holds", async () => {
      const { area } = await renderLog(true, true);
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("none");
    });

    it("should add nothing for a dropped channel that the log holds", async () => {
      const { key, channel } = await dropChannel(true, true);
      await expectAlways(async () => {
        const { channels } = await client.logs.retrieve(key);
        expect(channels.map((e) => e.channel)).toEqual([channel]);
      });
    });

    it("should add a dropped channel to the log", async () => {
      const { key, channel } = await dropChannel(true);
      await waitFor(async () => {
        const { channels } = await client.logs.retrieve(key);
        expect(channels.map((e) => e.channel)).toEqual([channel]);
      });
    });

    it("should take no video channel", async () => {
      const { key, area } = await renderLog(true, false, DataType.VIDEO);
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("none");
      fireEvent.drop(area, DRAG);
      await expectAlways(async () => {
        expect((await client.logs.retrieve(key)).channels).toEqual([]);
      });
    });

    it("should not add a dropped channel to a log that is not editable", async () => {
      const { key } = await dropChannel(false);
      await expectAlways(async () => {
        expect((await client.logs.retrieve(key)).channels).toEqual([]);
      });
    });
  });
});
