// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture } from "@/index";

/**
 * favorite opens an explorer from the palette, favorites each named item in it, and
 * closes the explorer's tab.
 */
export const favorite = async (
  session: capture.CaptureSession,
  command: string,
  names: readonly string[],
): Promise<void> => {
  const { page } = session;
  await capture.commandPalette(session, command);
  for (const name of names) {
    const item = page.locator(".lyra-list__item").filter({ hasText: name }).first();
    await session.waitFor(item);
    await capture.contextMenu(
      session,
      item.getByText(name, { exact: true }).first(),
      "Favorite",
    );
    session.endZoom();
    await session.settle(300);
  }
  const tab = page.locator(".console-mosaic .lyra-tabs__tab.lyra--selected").first();
  await session.click(tab.locator(".lyra-tabs__close").first(), { zoom: false });
  await session.settle(500);
};
