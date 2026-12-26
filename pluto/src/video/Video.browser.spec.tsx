// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  channel,
  DataType,
  framer,
  type ranger,
  user,
  video,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight, renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, id, TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, Suspense } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { aetherTest, createAsyncSynnaxWrapper } from "@/testutil";
import { Video } from "@/video";
import { playVideo, streamVideo, video as aetherVideo } from "@/video/aether";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const DRAG_HANDLE = "Drag channel";
const DRAG = { dataTransfer: new DataTransfer() };

const DragSource = ({ channelKey }: { channelKey: channel.Key }): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
  return (
    <button
      onDragStart={(event) =>
        startDrag({ event, items: [Channel.createHaulItem(channelKey)], preview: null })
      }
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};

const createStoredChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType: DataType.VIDEO });

const createChannel = async (
  dataType: DataType = DataType.VIDEO,
): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType, virtual: true });

const createVideo = async (
  channel?: channel.Key,
  range?: ranger.Key,
): Promise<video.Video> => {
  const project = await client.projects.create({ name: `video_${uuid.create()}` });
  return await client.videos.create({
    project: project.key,
    name: "Pad",
    channel,
    range,
  });
};

describe("Video", () => {
  let wrapper: FC<PropsWithChildren>;
  let recorder: ReturnType<
    typeof aetherTest.createRecorder<typeof aetherVideo.videoStateZ>
  >;
  const connect = async (as = client): Promise<void> => {
    recorder = aetherTest.createRecorder(
      aetherVideo.Video.TYPE,
      aetherVideo.videoStateZ,
    );
    const Synnax = await createAsyncSynnaxWrapper({
      client: as,
      additionalRegistry: recorder.registry,
      renderContext: canvasTest.record(),
    });
    wrapper = ({ children }) => (
      <Synnax>
        <Haul.Provider>{children}</Haul.Provider>
      </Synnax>
    );
  };
  beforeEach(async () => await connect());

  const renderVideo = async (
    key: video.Key,
    { dragged = 0, ...props }: Video.VideoProps & { dragged?: channel.Key } = {},
  ): Promise<HTMLElement> => {
    const Wrapper = wrapper;
    await renderThemed(
      <Wrapper>
        <Suspense>
          <DragSource channelKey={dragged} />
          <Video.Suspended videoKey={key}>
            <Video.Video {...props} />
          </Video.Suspended>
        </Suspense>
      </Wrapper>,
    );
    return await screen.findByRole("figure");
  };

  it("should stream the channel of the view, and play its recording", async () => {
    const { key: channel } = await createChannel();
    const { key } = await createVideo(channel);
    const area = await renderVideo(key);
    await waitFor(() =>
      expect(recorder.last()).toMatchObject({
        telem: streamVideo({ channel }),
        recording: playVideo({ channel }),
      }),
    );
    const { width } = area.getBoundingClientRect();
    await waitFor(() => expect(box.width(recorder.last()!.region)).toBe(width));
  });

  it("should show the caller's content while the view has no channel", async () => {
    const { key } = await createVideo();
    await renderVideo(key, { emptyContent: <p>Pick a camera</p> });
    expect(await screen.findByText("Pick a camera")).toBeTruthy();
  });

  it("should say that the view has no channel", async () => {
    const { key } = await createVideo();
    await renderVideo(key);
    expect(await screen.findByText("No channel")).toBeTruthy();
  });

  it("should say that the Core deleted its channel", async () => {
    const { key: channel } = await createChannel();
    const { key } = await createVideo(channel);
    await renderVideo(key);
    await act(async () => await client.channels.delete(channel));
    expect(await screen.findByText(Channel.DELETED_TEXT)).toBeTruthy();
  });

  it("should name a channel that holds no video, and never stream it", async () => {
    // Another client creates it, so the view has to look up its data type.
    const { key: channel, name } = await createTestClient().channels.create({
      name: id.create(),
      dataType: DataType.STRING,
      virtual: true,
    });
    const { key } = await createVideo(channel);
    await renderVideo(key);
    expect(await screen.findByText(`${name} holds no video`)).toBeTruthy();
    expect(recorder.states.map(({ telem }) => telem)).not.toContainEqual(
      streamVideo({ channel }),
    );
  });

  describe("range", () => {
    const timeRange = new TimeRange(TimeStamp.seconds(100), TimeStamp.seconds(200));
    const createRange = async () =>
      await client.ranges.create({ name: `Fire ${id.create()}`, timeRange });

    // Each source of live pictures that the view gave its worker.
    const streams = () =>
      recorder.states.filter(
        ({ telem }) => telem.type === streamVideo({ channel: 1 }).type,
      );

    it("should open at the start of the range, and span it", async () => {
      const { key: channel } = await createStoredChannel();
      const range = await createRange();
      const { key } = await createVideo(channel, range.key);
      await renderVideo(key);
      await waitFor(() => expect(recorder.last()?.range).toEqual(timeRange));
      expect(recorder.last()?.recording).toEqual(
        playVideo({ channel, start: timeRange.start }),
      );
      // A view that streamed first would show live video before the range.
      streams().forEach((s) => expect(s.range).toEqual(timeRange));
    });

    it("should stay where it opened when the range is edited", async () => {
      const { key: channel } = await createStoredChannel();
      const range = await createRange();
      const { key } = await createVideo(channel, range.key);
      await renderVideo(key);
      await waitFor(() => expect(recorder.last()?.range).toEqual(timeRange));
      const edited = new TimeRange(TimeStamp.seconds(150), TimeStamp.seconds(180));
      await act(async () => await client.ranges.setTimeRange(range.key, edited));
      await expectAlways(() => {
        expect(recorder.last()?.range).toEqual(timeRange);
        expect(recorder.last()?.recording).toEqual(
          playVideo({ channel, start: timeRange.start }),
        );
      });
      // Another range, then the edited one again, opens it at its new time.
      const other = await client.ranges.create({
        name: `Fire ${id.create()}`,
        timeRange: new TimeRange(TimeStamp.seconds(300), TimeStamp.seconds(400)),
      });
      for (const next of [other, range]) {
        const { timeRange: expected } = await client.ranges.retrieve(next.key);
        await act(
          async () =>
            await client.videos.dispatch(key, [
              video.set({ path: ["range"], value: next.key }),
            ]),
        );
        await waitFor(() => expect(recorder.last()?.range).toEqual(expected));
      }
      expect(recorder.last()?.range).toEqual(edited);
    });

    it("should say that the Core deleted the range, until it is restored", async () => {
      const { key: channel } = await createStoredChannel();
      const range = await createRange();
      const { key } = await createVideo(channel, range.key);
      await renderVideo(key);
      await waitFor(() => expect(recorder.last()?.range).toEqual(timeRange));
      await act(async () => await client.ranges.delete(range.key));
      expect(await screen.findByText("Deleted range")).toBeTruthy();
      await waitFor(() => expect(recorder.last()?.range).toBeUndefined());
      expect(streams()).not.toContain(recorder.last());
      await act(async () => {
        await client.ranges.create(range.payload);
      });
      await waitFor(() => expect(recorder.last()?.range).toEqual(timeRange));
      expect(screen.queryByText("Deleted range")).toBeNull();
    });

    it("should say that a channel that stores nothing has no recording", async () => {
      const { key: channel } = await createChannel();
      const { key } = await createVideo(channel, (await createRange()).key);
      await renderVideo(key);
      expect(await screen.findByText("Not recorded")).toBeTruthy();
      expect(streams()).toEqual([]);
    });

    it("should show no live video for a range that this Core does not hold", async () => {
      const { key: channel } = await createStoredChannel();
      const { key } = await createVideo(channel, uuid.create());
      await renderVideo(key);
      expect(await screen.findByText("Deleted range")).toBeTruthy();
      expect(streams()).toEqual([]);
    });

    it("should show no live video for a range that the user cannot read", async () => {
      const ch = await createStoredChannel();
      const { key } = await createVideo(ch.key, (await createRange()).key);
      await connect(
        await createTestClientWithPolicy(client, {
          name: id.create(),
          objects: [
            channel.resourceID(ch.key),
            video.resourceID(key),
            framer.TYPE_RESOURCE_ID,
            user.TYPE_RESOURCE_ID,
            access.role.TYPE_RESOURCE_ID,
            access.policy.TYPE_RESOURCE_ID,
          ],
          actions: ["retrieve"],
        }),
      );
      await renderVideo(key);
      expect(await screen.findByText("Unavailable range")).toBeTruthy();
      expect(streams()).toEqual([]);
    });
  });

  describe("channel drop", () => {
    const drag = async (editable: boolean, held = false, dataType?: DataType) => {
      const { key: dragged } = await createChannel(dataType);
      const { key: other } = await createChannel();
      const { key } = await createVideo(held ? dragged : other);
      const area = await renderVideo(key, {
        dragged,
        editable,
        extraContextMenuItems: <p>Extra</p>,
      });
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE), DRAG);
      fireEvent.dragEnter(area, DRAG);
      return { key, dragged, other, area };
    };

    it("should replace the channel of the view, and undo it from the menu", async () => {
      const { key, dragged, other, area } = await drag(true);
      expect(dropHighlight(area)).toBe("strong");
      fireEvent.drop(area, DRAG);
      await waitFor(async () =>
        expect((await client.videos.retrieve(key)).channel).toBe(dragged),
      );
      fireEvent.contextMenu(area);
      expect(await screen.findByText("Extra")).toBeTruthy();
      fireEvent.click(screen.getByText("Undo"));
      await waitFor(async () =>
        expect((await client.videos.retrieve(key)).channel).toBe(other),
      );
    });

    it("should not highlight for the channel it shows", async () => {
      const { area } = await drag(true, true);
      expect(dropHighlight(area)).toBe("none");
    });

    it("should not take a channel that holds no video", async () => {
      const { area } = await drag(true, false, DataType.STRING);
      expect(dropHighlight(area)).toBe("none");
    });

    it("should change nothing while it is not editable", async () => {
      const { key, other, area } = await drag(false);
      expect(dropHighlight(area)).toBe("none");
      fireEvent.drop(area, DRAG);
      await expectAlways(async () =>
        expect((await client.videos.retrieve(key)).channel).toBe(other),
      );
    });
  });
});
