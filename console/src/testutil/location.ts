// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Mock, onTestFinished, vi } from "vitest";

// jsdom's location is not assignable, so a test replaces the whole object.
const pinLocation = (value: Partial<Location>): void => {
  const original = window.location;
  Object.defineProperty(window, "location", { configurable: true, value });
  onTestFinished(() => {
    Object.defineProperty(window, "location", { configurable: true, value: original });
  });
};

/**
 * pinLocationReload replaces window.location.reload for the duration of the calling
 * test. The original location is restored automatically when the test finishes.
 * @returns the spy that takes the place of window.location.reload.
 */
export const pinLocationReload = (): Mock<() => void> => {
  const reload = vi.fn<() => void>();
  const { origin, href, search } = window.location;
  pinLocation({ origin, href, search, reload });
  return reload;
};

/**
 * pinLocationOrigin pins window.location.origin and search for the duration of the
 * calling test. jsdom's location is not assignable, so code that branches on the page
 * origin cannot be driven any other way. The original location is restored
 * automatically when the test finishes.
 * @returns the spy that takes the place of window.location.assign.
 */
export const pinLocationOrigin = (origin: string, search: string = ""): Mock => {
  const assign = vi.fn();
  pinLocation({ origin, search, assign });
  return assign;
};
