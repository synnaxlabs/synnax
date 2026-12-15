// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "zod/compile";

import { ResizeObserver } from "@juggle/resize-observer";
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

// Live-Core round-trips share the single test Core with the rest of the suite, so allow
// more than the 1s waitFor default.
configure({ asyncUtilTimeout: 5000, getElementError: createElementError() });

failOnConsoleOutput();

class MockIntersectionObserver {
  observe = vi.fn();
  disconnect = vi.fn();
  unobserve = vi.fn();
}

// Installed at module scope: an async describe body can open a socket at
// collection time, before any beforeAll runs.
installTestWebSocket();

preloadTimeLanguage();

installDragEvent();

// install puts a global that jsdom lacks on the window, as a property and not a stub,
// so a spec that stubs it and then unstubs every global gets it back.
const install = (name: string, value: unknown): void => {
  Object.defineProperty(globalThis, name, {
    value,
    configurable: true,
    writable: true,
  });
};

install("ResizeObserver", ResizeObserver);
install("OffscreenCanvas", {});
install("IntersectionObserver", MockIntersectionObserver);
// jsdom does not implement matchMedia. Every query reports no match and never changes.
install("matchMedia", (media: string): MediaQueryList =>
  Object.assign(new EventTarget(), {
    media,
    matches: false,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
  }),
);

beforeAll(() => {
  Element.prototype.setPointerCapture = () => {};
  Element.prototype.releasePointerCapture = () => {};
  Element.prototype.hasPointerCapture = () => false;
  Element.prototype.scrollIntoView = () => {};
  installInnerText();
  // jsdom has no font set. Fonts never load, so no load event fires.
  Object.defineProperty(document, "fonts", {
    value: new EventTarget(),
    configurable: true,
  });
});

afterAll(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});
