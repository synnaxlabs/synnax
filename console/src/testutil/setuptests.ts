// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";
import "fake-indexeddb/auto";

import {
  createElementError,
  installDragEvent,
  installInnerText,
  preloadTimeLanguage,
} from "@synnaxlabs/lyra/testutil";
import { failOnConsoleOutput } from "@synnaxlabs/x/testutil";
import { configure } from "@testing-library/react";
import { afterAll, beforeAll, vi } from "vitest";

import { installTestWebSocket } from "@/testutil/websocket";

// Live-core round-trips share the single test Core with the rest of the suite, so allow
// more than the 1s waitFor default.
configure({ asyncUtilTimeout: 5000, getElementError: createElementError() });

failOnConsoleOutput();

// Clients constructed at spec module scope start connecting immediately, so the
// crash-proof WebSocket must be in place before spec imports, not in beforeAll.
installTestWebSocket();

installDragEvent();

// jsdom lays everything out at zero size, which collapses virtualized lists and trees
// to no rows. Every element measures 100x100 instead, and ResizeObserver (absent in
// jsdom, constructed unconditionally by pluto's useResize) reports a matching size.
// Consequently no console spec can assert measured pixel geometry: it is all fake.
const RECT: DOMRect = {
  top: 0,
  left: 0,
  width: 100,
  height: 100,
  bottom: 100,
  right: 100,
  x: 0,
  y: 0,
  toJSON: () => "",
};

class SizeFiringResizeObserver implements ResizeObserver {
  private readonly callback: ResizeObserverCallback;

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback;
  }

  observe(target: Element): void {
    this.callback(
      [
        {
          target,
          contentRect: target.getBoundingClientRect(),
          borderBoxSize: [{ blockSize: 100, inlineSize: 100 }],
          contentBoxSize: [{ blockSize: 100, inlineSize: 100 }],
          devicePixelContentBoxSize: [{ blockSize: 100, inlineSize: 100 }],
        },
      ],
      this,
    );
  }

  unobserve(): void {}

  disconnect(): void {}
}

class IntersectionObserverMock {
  observe = vi.fn();
  unobserve = vi.fn();
  disconnect = vi.fn();
}

preloadTimeLanguage();

beforeAll(() => {
  vi.stubGlobal("ResizeObserver", SizeFiringResizeObserver);
  vi.stubGlobal("IntersectionObserver", IntersectionObserverMock);
  // jsdom implements no pointer capture.
  HTMLElement.prototype.setPointerCapture = () => {};
  HTMLElement.prototype.releasePointerCapture = () => {};
  Object.defineProperty(Element.prototype, "getBoundingClientRect", {
    configurable: true,
    writable: true,
    value: () => RECT,
  });
  Object.defineProperty(Element.prototype, "clientWidth", {
    configurable: true,
    get: () => RECT.width,
  });
  Object.defineProperty(Element.prototype, "clientHeight", {
    configurable: true,
    get: () => RECT.height,
  });
  // jsdom has no canvas backend. Its getContext already returns null, but it logs "Not
  // implemented" on every call.
  HTMLCanvasElement.prototype.getContext = () => null;
  // jsdom has no font set. Fonts never load, so Lyra's tag step sees no load event.
  Object.defineProperty(document, "fonts", {
    value: new EventTarget(),
    configurable: true,
  });
  // jsdom does not implement scrollIntoView; pluto's Tabs.Selector calls it to reveal
  // the selected tab.
  if (typeof Element.prototype.scrollIntoView !== "function")
    Element.prototype.scrollIntoView = () => {};
  installInnerText();
});

afterAll(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});
