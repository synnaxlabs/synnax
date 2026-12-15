// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log as clientLog } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight, renderThemed } from "@synnaxlabs/lyra/styletest";
import { id, TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, Suspense } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { aether } from "@/aether/aether";
import { Channel } from "@/channel";
import { Log } from "@/log";
import { log } from "@/log/aether";
import { Ranger } from "@/ranger";
import { createAsyncSynnaxWrapper } from "@/testutil";

// Stands in for the worker-side log and keeps each state the Log sends it.
const createRecorder = () => {
  const states: unknown[] = [];
  class Recorder extends aether.Leaf<typeof log.logStateZ> {
    static readonly TYPE = log.Log.TYPE;
    override schema = log.logStateZ;

    override afterUpdate(): void {
      states.push(this.state);
    }
  }
  return { registry: { [Recorder.TYPE]: Recorder }, last: () => states.at(-1) };
};

const client = createTestClient();

const DRAG_HANDLE = "Drag channel";

const DRAG = { dataTransfer: new DataTransfer() };

const DragSource = ({ items }: { items: Haul.Item[] }): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <button
      onDragStart={(event) => startDrag({ event, items, preview: null })}
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};

describe("Log", () => {
  let wrapper: FC<PropsWithChildren>;
  let recorder: ReturnType<typeof createRecorder>;
  beforeEach(async () => {
    recorder = createRecorder();
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: recorder.registry,
    });
    wrapper = ({ children }) => (
      <Synnax>
        <Haul.Provider>{children}</Haul.Provider>
      </Synnax>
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
    await act(async () => {
      render(
        <Suspense>
          <Log.Suspended logKey={created.key}>
            <Log.Log />
          </Log.Suspended>
        </Suspense>,
        { wrapper },
      );
    });
    await waitFor(() =>
      expect(recorder.last()).toMatchObject({
        timestampsHidden: true,
        channelNamesHidden: true,
        timestampPrecision: 2,
        channels: [],
      }),
    );
  });

  describe("channel drop", () => {
    const renderLog = async (editable: boolean, held = false) => {
      const project = await client.projects.create({ name: `log_${uuid.create()}` });
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.STRING,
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
            <DragSource items={[Channel.createHaulItem(ch.key)]} />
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

    it("should not add a dropped channel to a log that is not editable", async () => {
      const { key } = await dropChannel(false);
      await expectAlways(async () => {
        expect((await client.logs.retrieve(key)).channels).toEqual([]);
      });
    });
  });

  describe("range drop", () => {
    const RANGE_ITEM: Ranger.HaulItem = {
      type: Ranger.HAUL_TYPE,
      key: "range",
      data: {
        key: "range",
        name: "Range",
        timeRange: new TimeRange(TimeStamp.seconds(10), TimeStamp.seconds(20)).numeric,
      },
    };

    const renderLog = async (props: Log.LogProps) => {
      const project = await client.projects.create({ name: `log_${uuid.create()}` });
      const created = await client.logs.create({ project: project.key, name: "range" });
      const Wrapper = wrapper;
      await renderThemed(
        <Wrapper>
          <Suspense>
            <DragSource items={[RANGE_ITEM]} />
            <Log.Suspended logKey={created.key}>
              <Log.Log {...props} />
            </Log.Suspended>
          </Suspense>
        </Wrapper>,
      );
      const area = await screen.findByRole("log");
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE), DRAG);
      return area;
    };

    it("should highlight the log during a range drag and strongly under it", async () => {
      const area = await renderLog({ onDropRange: vi.fn() });
      expect(dropHighlight(area)).toBe("light");
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("strong");
      fireEvent.dragLeave(area, DRAG);
      expect(dropHighlight(area)).toBe("light");
    });

    it("should not highlight a log that takes no range", async () => {
      const area = await renderLog({});
      fireEvent.dragEnter(area, DRAG);
      expect(dropHighlight(area)).toBe("none");
    });
  });
});
