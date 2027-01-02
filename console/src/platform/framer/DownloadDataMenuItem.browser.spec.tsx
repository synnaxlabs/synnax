// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Framer } from "@/platform/framer";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { findButton } from "@/platform/modals/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";
import { captureBrowserDownloads } from "@/testutil";

const client = createTestClient();

describe("DownloadDataMenuItem", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should download the last hour", async () => {
    const downloads = captureBrowserDownloads();
    const ch = await newStoredChannel(client);
    const now = TimeStamp.now();
    const times = [now.sub(TimeSpan.hours(2)), now.sub(TimeSpan.minutes(30))];
    await client.write(times[0], { time: times, [ch.key]: [1, 2] });
    await renderResourceMenu(
      <Menu.Menu>
        <Framer.DownloadDataMenuItem channels={[ch.key]} name={ch.name} />
      </Menu.Menu>,
      { client },
    );
    fireEvent.click(await screen.findByText("Download data"));
    await findDownloadDialog();
    const button = findButton("Download");
    await waitFor(() => expect(button.getAttribute("aria-disabled")).not.toBe("true"));
    fireEvent.click(button);
    await waitFor(() => expect(downloads.blobs).toHaveLength(1));
    const [, ...samples] = (await downloads.blobs[0].text()).trim().split("\n");
    expect(samples.map((line) => Number(line.split(",").at(-1)))).toEqual([2]);
    expect(downloads.anchors[0].download).toEqual(`${ch.name}.csv`);
  });
});
