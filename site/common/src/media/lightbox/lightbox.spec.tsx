// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import reactRenderer from "@astrojs/react/server.js";
import { experimental_AstroContainer } from "astro/container";
import { renderToString } from "react-dom/server";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { builtinEnvironments } from "vitest/runtime";

import { Media } from "..";
import Lightbox from "../Lightbox.astro";
import { playback } from "../playback";
import videos from "../videos.json";
import { lightbox } from ".";

const [ID] = Object.keys(videos);

let dialogHTML = "";
let duration = 10;
let teardown: (global: typeof globalThis) => unknown = () => {};

const show = (media: string): void => {
  const article = `<article><h2>Create a plot</h2>${media}</article>`;
  document.body.innerHTML = dialogHTML + article;
  document.dispatchEvent(new Event("astro:after-swap"));
};

const find = <E extends Element>(selector: string): E => {
  const el = document.querySelector<E>(selector);
  if (el == null) throw new Error(`no element matches ${selector}`);
  return el;
};

const dialog = (): HTMLDialogElement => find(".docs-lightbox");

const control = (name: string): HTMLElement => find(`.docs-lightbox__${name}`);

const openVideo = (): HTMLVideoElement => {
  show(renderToString(<Media.Video id={ID} label="A video" />));
  const video = find<HTMLVideoElement>("video");
  video.click();
  return video;
};

const press = (key: string): void => {
  dialog().dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
};

const scrub = (value: number): void => {
  const input = find<HTMLInputElement>(".docs-lightbox__scrubber > input");
  input.value = String(value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
};

describe("lightbox", () => {
  beforeAll(async () => {
    const container = await experimental_AstroContainer.create();
    container.addServerRenderer({ name: "@astrojs/react", renderer: reactRenderer });
    dialogHTML = await container.renderToString(Lightbox);
    // Astro renders only outside the browser, so the DOM arrives after the render.
    ({ teardown } = await builtinEnvironments.jsdom.setup(globalThis, {}));
    // Reduced motion skips the open and close animations, which jsdom cannot run.
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === playback.REDUCED_MOTION,
      addEventListener: () => {},
    }));
    // jsdom has no modal dialogs or media playback, so these act as the browser would.
    Object.defineProperties(HTMLDialogElement.prototype, {
      showModal: {
        configurable: true,
        value(this: HTMLDialogElement) {
          this.open = true;
        },
      },
      close: {
        configurable: true,
        value(this: HTMLDialogElement) {
          this.open = false;
          this.dispatchEvent(new Event("close"));
        },
      },
    });
    Object.defineProperty(Element.prototype, "getAnimations", {
      configurable: true,
      value: () => [],
    });
    const paused = new WeakMap<HTMLMediaElement, boolean>();
    const times = new WeakMap<HTMLMediaElement, number>();
    vi.spyOn(HTMLMediaElement.prototype, "paused", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      return paused.get(this) ?? true;
    });
    vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.set(this, false);
      return Promise.resolve();
    });
    vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.set(this, true);
    });
    vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockImplementation(
      () => duration,
    );
    vi.spyOn(HTMLMediaElement.prototype, "currentTime", "get").mockImplementation(
      function (this: HTMLMediaElement) {
        return times.get(this) ?? 0;
      },
    );
    vi.spyOn(HTMLMediaElement.prototype, "currentTime", "set").mockImplementation(
      function (this: HTMLMediaElement, time: number) {
        if (!Number.isFinite(time)) throw new TypeError("non-finite currentTime");
        times.set(this, time);
      },
    );
    lightbox.start();
  });

  afterAll(async () => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    await teardown(globalThis);
  });

  beforeEach(() => {
    duration = 10;
  });

  describe("open and close", () => {
    it("should show the time in digits of equal width", () => {
      openVideo();
      expect(control("time").classList).toContain("lyra-text--numeric");
    });

    it("should move a clicked video into the dialog and hold its place", () => {
      const video = openVideo();
      expect(dialog().open).toBe(true);
      expect(control("stage").contains(video)).toBe(true);
      expect(
        document.querySelector("article .docs-lightbox__placeholder"),
      ).not.toBeNull();
    });

    it("should caption a video with its label", () => {
      openVideo();
      expect(control("caption").textContent).toBe("A video");
      expect(dialog().getAttribute("aria-label")).toBe("A video");
    });

    it("should caption a decorative image with the heading of its section", () => {
      show('<img class="docs-image" src="still.webp" alt="">');
      find<HTMLElement>(".docs-image").click();
      expect(control("caption").textContent).toBe("Create a plot");
    });

    it("should caption an image with its text alternative", () => {
      show(
        '<picture class="docs-picture">' +
          '<img class="docs-image" src="still.webp" alt="The plot toolbar">' +
          "</picture>",
      );
      find<HTMLElement>(".docs-image").click();
      expect(control("caption").textContent).toBe("The plot toolbar");
    });

    it("should size an expanded image to the viewport, up to its width", () => {
      const sized = '="min(100vw, 732px)"';
      show(
        '<picture class="docs-picture">' +
          `<source type="image/avif" srcset="a.avif 640w, b.avif 2560w" sizes${sized}>` +
          `<img class="docs-image" src="a.webp" srcset="a.webp 640w" sizes${sized} ` +
          'width="1600" height="1000" alt="">' +
          "</picture>",
      );
      const img = find<HTMLImageElement>(".docs-image");
      img.click();
      const stage = find(".docs-lightbox__stage");
      expect(
        [...stage.querySelectorAll("source, img")].map((el) =>
          el.getAttribute("sizes"),
        ),
      ).toEqual(["min(100vw, 1600px)", "min(100vw, 1600px)"]);
      dialog().dispatchEvent(new Event("close"));
      expect(img.getAttribute("sizes")).toBe("min(100vw, 732px)");
      expect(document.querySelector("article source")?.getAttribute("sizes")).toBe(
        "min(100vw, 732px)",
      );
    });

    it("should return the video to the page when the close button is clicked", () => {
      const video = openVideo();
      control("close").click();
      expect(dialog().open).toBe(false);
      expect(document.querySelector("article")?.contains(video)).toBe(true);
      expect(document.querySelector(".docs-lightbox__placeholder")).toBeNull();
    });

    it("should close on Escape", () => {
      openVideo();
      dialog().dispatchEvent(new Event("cancel", { cancelable: true }));
      expect(dialog().open).toBe(false);
    });
  });

  describe("video controls", () => {
    it("should play and pause from the buttons", () => {
      const video = openVideo();
      control("play").click();
      expect(video.paused).toBe(false);
      control("pause").click();
      expect(video.paused).toBe(true);
    });

    it("should seek to the scrubber position", () => {
      const video = openVideo();
      scrub(0.5);
      expect(video.currentTime).toBe(5);
    });

    it("should step with the arrow keys within the video", () => {
      const video = openVideo();
      press("ArrowLeft");
      expect(video.currentTime).toBe(0);
      scrub(0.95);
      press("ArrowRight");
      expect(video.currentTime).toBe(10);
    });

    it("should not seek before the video has a duration", () => {
      duration = NaN;
      const errors: unknown[] = [];
      const onError = (e: ErrorEvent): number => errors.push(e.error);
      window.addEventListener("error", onError);
      const video = openVideo();
      scrub(0.5);
      press("ArrowRight");
      window.removeEventListener("error", onError);
      expect(errors).toEqual([]);
      expect(video.currentTime).toBe(0);
    });

    it("should cycle the speed and reset it on close", () => {
      const video = openVideo();
      control("speed").click();
      expect(video.playbackRate).toBe(1.5);
      expect(control("speed").textContent).toBe("1.5×");
      control("close").click();
      expect(video.playbackRate).toBe(1);
    });
  });
});
