// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ResizeObserver } from "@juggle/resize-observer";
import { afterAll, beforeAll, vi } from "vitest";

/**
 * stubBackground stubs the ResizeObserver, matchMedia, and canvas that Lyra's
 * background uses, which jsdom lacks, for the specs of the enclosing suite.
 */
export const stubBackground = (): void => {
  beforeAll(() => {
    vi.stubGlobal("ResizeObserver", ResizeObserver);
    vi.stubGlobal("matchMedia", (media: string): MediaQueryList =>
      Object.assign(new EventTarget(), {
        media,
        matches: false,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
      }),
    );
    HTMLCanvasElement.prototype.getContext = () => null;
  });

  afterAll(() => {
    vi.unstubAllGlobals();
  });
};

/**
 * createClerkStores returns the stores of `@clerk/astro/client` for a `vi.mock`
 * factory. Each store hands a new subscriber its current value, and no user signs in.
 */
export const createClerkStores = (loaded: () => boolean, clerk: () => unknown) => {
  const store = <T>(value: () => T) => ({
    subscribe: (listener: (value: T) => void) => {
      listener(value());
      return () => {};
    },
  });
  return {
    $isLoadedStore: store(loaded),
    $clerkStore: store(clerk),
    $userStore: store(() => null),
  };
};
