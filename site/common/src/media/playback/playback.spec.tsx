// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { renderToString } from "react-dom/server";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { Media } from "..";
import videos from "../videos.json";
import { playback } from ".";

const [ID, OTHER_ID] = Object.keys(videos);

let touch = false;
let schemeChange: (() => void) | null = null;
let intersect: IntersectionObserverCallback | null = null;
let near: IntersectionObserverCallback | null = null;
const unobserve = vi.fn();
const load = vi.fn();

class Observer {
  constructor(
    callback: IntersectionObserverCallback,
    { rootMargin }: IntersectionObserverInit,
  ) {
    if (rootMargin == null) intersect = callback;
    else near = callback;
  }
  observe = vi.fn();
  unobserve = unobserve;
  disconnect = vi.fn();
}

const show = (...ids: string[]): HTMLVideoElement[] => {
  document.body.innerHTML = ids
    .map((id) => renderToString(<Media.Video id={id} label="A video" />))
    .join("");
  document.dispatchEvent(new Event("astro:after-swap"));
  return [...document.querySelectorAll("video")];
};

const scroll = (video: HTMLVideoElement, isIntersecting: boolean): void =>
  intersect?.(
    [{ target: video, isIntersecting } as unknown as IntersectionObserverEntry],
    {} as IntersectionObserver,
  );

const approach = (video: HTMLVideoElement, isIntersecting: boolean): void =>
  near?.([{ target: video, isIntersecting } as unknown as IntersectionObserverEntry], {
    unobserve,
  } as unknown as IntersectionObserver);

const playing = (video: HTMLVideoElement): boolean =>
  video.parentElement?.classList.contains("docs-video--playing") ?? false;

describe("video", () => {
  beforeAll(() => {
    vi.stubGlobal("IntersectionObserver", Observer);
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query.includes("pointer: coarse") && touch,
      addEventListener: (_: string, listener: () => void) => {
        if (query.includes("color-scheme")) schemeChange = listener;
      },
    }));
    // jsdom has no media playback, so these act as the browser would.
    const paused = new WeakMap<HTMLMediaElement, boolean>();
    vi.spyOn(HTMLMediaElement.prototype, "paused", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      return paused.get(this) ?? true;
    });
    vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.set(this, false);
      this.dispatchEvent(new Event("play"));
      return Promise.resolve();
    });
    vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.set(this, true);
      this.dispatchEvent(new Event("pause"));
    });
    // A load stops playback with an emptied event, not a pause event.
    vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.set(this, true);
      this.dispatchEvent(new Event("emptied"));
      load(this);
    });
    playback.start();
  });

  afterAll(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  beforeEach(() => {
    touch = false;
    load.mockClear();
  });

  describe("loading", () => {
    it("should load nothing of a video far from the view", () => {
      const [video] = show(ID);
      approach(video, false);
      expect(video.getAttribute("preload")).toBe("none");
    });

    it("should load the first frame of a video that nears the view", () => {
      const [video, other] = show(ID, OTHER_ID);
      approach(video, true);
      expect(video.getAttribute("preload")).toBe("metadata");
      expect(other.getAttribute("preload")).toBe("none");
      expect(unobserve).toHaveBeenCalledWith(video);
      expect(video.paused).toBe(true);
    });
  });

  describe("pointer devices", () => {
    it("should play a video in view and hide its play button", () => {
      const [video] = show(ID);
      scroll(video, true);
      expect(video.paused).toBe(false);
      expect(playing(video)).toBe(true);
    });

    it("should pause a video that leaves the view", () => {
      const [video] = show(ID);
      scroll(video, true);
      scroll(video, false);
      expect(video.paused).toBe(true);
      expect(playing(video)).toBe(false);
    });

    it("should ignore taps", () => {
      const [video] = show(ID);
      video.click();
      expect(video.paused).toBe(true);
    });
  });

  describe("touch devices", () => {
    beforeEach(() => {
      touch = true;
    });

    it("should wait for a tap instead of playing in view", () => {
      const [video] = show(ID);
      scroll(video, true);
      expect(video.paused).toBe(true);
    });

    it("should toggle playback on a tap on the video or its play button", () => {
      const [video] = show(ID);
      (document.querySelector(".docs-video__play") as HTMLElement).click();
      expect(playing(video)).toBe(true);
      video.click();
      expect(playing(video)).toBe(false);
    });

    it("should pause a video that leaves the view", () => {
      const [video] = show(ID);
      video.click();
      scroll(video, false);
      expect(video.paused).toBe(true);
    });
  });

  it("should reload themed videos when the color scheme changes", () => {
    document.body.innerHTML =
      renderToString(<Media.Video id={ID} label="A video" />) +
      renderToString(<Media.Video id={OTHER_ID} label="A video" themed={false} />);
    schemeChange?.();
    expect(load).toHaveBeenCalledExactlyOnceWith(document.querySelector("video"));
  });

  it("should keep playing a video that played when the color scheme changes", () => {
    const [video] = show(ID);
    scroll(video, true);
    schemeChange?.();
    expect(video.paused).toBe(false);
    expect(playing(video)).toBe(true);
  });

  it("should draw a video as paused when it fails to play after a reload", () => {
    const [video] = show(ID);
    scroll(video, true);
    vi.spyOn(HTMLMediaElement.prototype, "play").mockRejectedValueOnce(
      new DOMException("blocked", "NotAllowedError"),
    );
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    schemeChange?.();
    expect(video.paused).toBe(true);
    expect(playing(video)).toBe(false);
    error.mockRestore();
  });

  it("should keep a paused video paused when the color scheme changes", () => {
    const [video] = show(ID);
    schemeChange?.();
    expect(video.paused).toBe(true);
    expect(playing(video)).toBe(false);
  });
});
