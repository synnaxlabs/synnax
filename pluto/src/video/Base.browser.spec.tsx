// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, height, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";

import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { Video } from "@/video";
import { video, VideoFactory } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const WIDTH = 600;
const HEIGHT = 400;

describe("Video.Base strip", () => {
  let player: videoTest.TestVideoPlayer;
  let recorder: ReturnType<typeof canvasTest.record>;
  beforeEach(() => {
    player = new videoTest.TestVideoPlayer();
    recorder = canvasTest.record();
  });

  const strip = (): Locator => page.getByRole("group", { name: "Recorded video" });

  // The part of the canvas that the newest request to draw the strip covers.
  const drawn = (): box.Box =>
    recorder.loopCalls
      .flatMap(({ args }) => args)
      .findLast(({ canvases }) => canvases.includes("upper2d"))!.region;

  const mount = async (
    props: Video.BaseProps = {},
    viewHeight: number = HEIGHT,
  ): Promise<HTMLElement> => {
    const source = new videoTest.TestVideoSource();
    const Wrapper = createSynnaxWrapper({
      client: null,
      additionalRegistry: video.REGISTRY,
      renderContext: recorder,
      telemFactories: [new telemTest.TestFactory(), new VideoFactory(null)],
    });
    await renderThemed(
      <Wrapper>
        <div style={{ width: WIDTH, height: viewHeight }}>
          <Video.Base telem={{ live: source.spec, player: player.spec }} {...props} />
        </div>
      </Wrapper>,
    );
    return await screen.findByRole("figure");
  };

  // The worker draws the strip once, which gives the element its height.
  const mountRecorded = async (
    props?: Video.BaseProps,
    viewHeight?: number,
  ): Promise<HTMLElement> => {
    const now = TimeStamp.now();
    player.recorded = [new TimeRange(now.sub(TimeSpan.minutes(5)), now)];
    const area = await mount(props, viewHeight);
    await strip().findElement();
    await act(async () => recorder.renderLast(video.Video.TYPE));
    await waitFor(() => expect(height(strip().element())).toBeGreaterThan(0));
    return area;
  };

  it("should fill the view with the picture when nothing is recorded", async () => {
    const area = await mount();
    expect(area.children).toHaveLength(1);
    expect(height(area.children[0])).toBe(HEIGHT);
  });

  it("should end the picture where the strip starts", async () => {
    const area = await mountRecorded();
    const [picture, under] = area.children;
    expect(picture.getBoundingClientRect().bottom).toBe(
      under.getBoundingClientRect().top,
    );
    expect(under.getBoundingClientRect().bottom).toBe(
      area.getBoundingClientRect().bottom,
    );
    expect(computed(under, "border-top-color")).toBe(resolve("var(--pluto-gray-l4)"));
  });

  it("should draw the strip where it moves when the view changes height", async () => {
    const area = await mountRecorded();
    // The growth of the strip reports its place too, so the view resizes after it.
    await waitFor(() =>
      expect(box.height(drawn())).toBeGreaterThan(height(strip().element())),
    );
    const before = box.bottom(drawn());
    area.parentElement!.style.height = `${HEIGHT / 2}px`;
    await waitFor(() => expect(box.bottom(drawn())).toBe(before - HEIGHT / 2));
  });

  it("should draw the strip where it is in a view too short for a picture", async () => {
    const area = await mountRecorded({}, 1);
    expect(height(area.children[0])).toBe(0);
    await waitFor(() =>
      expect(box.bottom(drawn())).toBe(
        strip().element().getBoundingClientRect().bottom,
      ),
    );
  });

  it("should show keyframes during a drag, and the exact picture on release", async () => {
    await mountRecorded();
    const seek = vi.spyOn(player, "seek");
    await userEvent.dragAndDrop(strip(), strip(), {
      sourcePosition: { x: 300, y: 5 },
      targetPosition: { x: 100, y: 5 },
    });
    await waitFor(() => expect(seek.mock.lastCall?.[1]).toBe(false));
    const calls = seek.mock.calls;
    expect(calls.slice(0, -1).every(([, dragging]) => dragging)).toBe(true);
    expect(calls.length).toBeGreaterThan(2);
    expect(calls.at(-1)![0].before(calls[0][0])).toBe(true);
  });

  it("should keep a drag that leaves the strip", async () => {
    const area = await mountRecorded();
    const seek = vi.spyOn(player, "seek");
    await userEvent.dragAndDrop(strip(), page.elementLocator(area), {
      sourcePosition: { x: 300, y: 5 },
      targetPosition: { x: 200, y: 20 },
    });
    await waitFor(() => expect(seek.mock.lastCall?.[1]).toBe(false));
  });

  it("should not seek while the pointer only passes over it", async () => {
    await mountRecorded();
    const seek = vi.spyOn(player, "seek");
    recorder.clear();
    await userEvent.hover(strip(), { position: { x: 100, y: 5 } });
    await waitFor(() => expect(recorder.loopCalls.length).toBeGreaterThan(0));
    await userEvent.click(strip(), { button: "right", position: { x: 100, y: 5 } });
    await userEvent.click(strip(), { position: { x: 200, y: 5 } });
    await waitFor(() =>
      expect(seek.mock.calls.map(([, d]) => d)).toEqual([true, false]),
    );
  });

  it("should take the wheel from the page", async () => {
    await mountRecorded();
    recorder.clear();
    expect(fireEvent.wheel(strip().element(), { deltaY: 10 })).toBe(false);
    await waitFor(() => expect(recorder.loopCalls.length).toBeGreaterThan(0));
  });

  it("should keep a double click from the view", async () => {
    const onDoubleClick = vi.fn();
    const area = await mountRecorded({ onDoubleClick });
    await userEvent.dblClick(strip());
    expect(onDoubleClick).not.toHaveBeenCalled();
    await userEvent.dblClick(area.children[0]);
    expect(onDoubleClick).toHaveBeenCalledOnce();
  });
});
