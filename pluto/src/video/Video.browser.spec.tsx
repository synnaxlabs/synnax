// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type video } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { dropHighlight, renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, id, uuid } from "@synnaxlabs/x";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, Suspense } from "react";
import { beforeEach, describe, expect, it } from "vitest";

import { aether } from "@/aether/aether";
import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Video } from "@/video";
import { streamVideo, video as aetherVideo } from "@/video/aether";

// Stands in for the worker-side view and keeps each state that main sends it.
const createRecorder = () => {
  const states: aetherVideo.Video["state"][] = [];
  class Recorder extends aether.Leaf<typeof aetherVideo.videoStateZ> {
    static readonly TYPE = aetherVideo.Video.TYPE;
    override schema = aetherVideo.videoStateZ;

    override afterUpdate(): void {
      states.push(this.state);
    }
  }
  return { registry: { [Recorder.TYPE]: Recorder }, last: () => states.at(-1), states };
};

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

const createChannel = async (
  dataType: DataType = DataType.VIDEO,
): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType, virtual: true });

const createVideo = async (channel?: channel.Key): Promise<video.Video> => {
  const project = await client.projects.create({ name: `video_${uuid.create()}` });
  return await client.videos.create({ project: project.key, name: "Pad", channel });
};

describe("Video", () => {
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

  const renderVideo = async (
    key: video.Key,
    { dragged = 0, ...props }: Video.VideoProps & { dragged?: channel.Key } = {},
  ): Promise<HTMLElement> => {
    const Wrapper = wrapper;
    await renderThemed(
      <Wrapper>
        <Suspense>
          {/* Stands in for the canvas that the region is relative to. */}
          <canvas className="pluto-canvas--lower2d" />
          <DragSource channelKey={dragged} />
          <Video.Suspended videoKey={key}>
            <Video.Video {...props} />
          </Video.Suspended>
        </Suspense>
      </Wrapper>,
    );
    return await screen.findByRole("figure");
  };

  it("should stream the channel of the view", async () => {
    const { key: channel } = await createChannel();
    const { key } = await createVideo(channel);
    const area = await renderVideo(key);
    await waitFor(() =>
      expect(recorder.last()?.telem).toEqual(streamVideo({ channel })),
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
