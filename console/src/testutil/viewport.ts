// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { onTestFinished } from "vitest";

/** Sizes the window of a browser spec until the spec ends. */
export const setViewport = async (width: number, height: number): Promise<void> => {
  const { page, server } = await import("vitest/browser");
  const initial = server.config.browser.viewport;
  onTestFinished(async () => await page.viewport(initial.width, initial.height));
  await page.viewport(width, height);
};
