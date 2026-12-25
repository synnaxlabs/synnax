// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type ranger,
  type sift,
  type status,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { Modals } from "@/platform/modals";
import { createTestRange } from "@/platform/range/testutil";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const START = TimeStamp.seconds(10);

// The environment sits on a new rack with no uploader, so a pending upload stays
// pending.
const createUpload = async (
  rng: ranger.Range,
  variant: status.Variant,
  reached: TimeSpan[] = [TimeSpan.seconds(5)],
  description?: string,
  ended: boolean = false,
) => {
  const dev = await createSiftEnvironment(client);
  const channels = await client.channels.create(
    reached.map(() => ({ name: uniqueName("sent"), dataType: "float32" })),
  );
  return await client.statuses.set<typeof sift.uploadDetailsZ>({
    key: `sift_upload:${uniqueName("upload")}`,
    name: rng.name,
    variant,
    message: "Uploading to Sift",
    description,
    time: TimeStamp.now(),
    details: {
      device: dev.key,
      range: rng.key,
      timeRange: new TimeRange(START, START.add(TimeSpan.seconds(10))),
      channels: channels.map(({ key }) => key),
      asset: "stand",
      positions: channels.map(({ key }, i) => ({
        channel: key,
        time: START.add(reached[i]),
      })),
      samples: 5,
      ended,
    },
  });
};

const renderUploads = async (rangeKey: ranger.Key) => {
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <>
      <Sift.Range.Uploads rangeKey={rangeKey} />
      <Modals.Stack />
    </>,
    { wrapper },
  );
};

const createRange = async () =>
  await createTestRange(client, {
    name: uniqueName("hotfire"),
    timeRange: new TimeRange(START, START.add(TimeSpan.seconds(10))),
  });

describe("Sift.Range.Uploads", () => {
  it("should show each upload of the range with its progress", async () => {
    const rng = await createRange();
    await createUpload(rng, "loading");
    await renderUploads(rng.key);
    expect(await screen.findByText("stand")).toBeTruthy();
    expect(screen.getByText("Uploading to Sift")).toBeTruthy();
    expect(treatment(screen.getByText("50%"))).toBe("numeric");
  });

  it("should show no progress before the first checkpoint", async () => {
    const rng = await createRange();
    await createUpload(rng, "loading", []);
    await renderUploads(rng.key);
    expect(await screen.findByText("0%")).toBeTruthy();
  });

  it("should show the progress of the channel furthest behind", async () => {
    const rng = await createRange();
    await createUpload(rng, "loading", [TimeSpan.seconds(8), TimeSpan.seconds(4)]);
    await renderUploads(rng.key);
    expect(await screen.findByText("40%")).toBeTruthy();
  });

  it("should stop the progress at 100%", async () => {
    const rng = await createRange();
    await createUpload(rng, "loading", [TimeSpan.seconds(20)]);
    await renderUploads(rng.key);
    expect(await screen.findByText("100%")).toBeTruthy();
  });

  it("should show the error when the uploads fail to list", async () => {
    await createSiftEnvironment(client);
    await renderUploads("not-a-range");
    expect(await screen.findByText("Failed to retrieve Sift uploads")).toBeTruthy();
  });

  it("should open the upload modal for the range from the header", async () => {
    const rng = await createRange();
    await createUpload(rng, "success");
    await renderUploads(rng.key);
    fireEvent.click(await screen.findByRole("button", { name: "Upload to Sift" }));
    expect(await screen.findByText(`Upload ${rng.name} to Sift`)).toBeTruthy();
  });

  it("should show a retrying upload as pending", async () => {
    const rng = await createRange();
    await createUpload(rng, "warning");
    await renderUploads(rng.key);
    expect(await screen.findByText("50%")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cancel upload" })).toBeTruthy();
  });

  it("should show an upload that ended with a warning as finished", async () => {
    const rng = await createRange();
    await createUpload(rng, "warning", undefined, undefined, true);
    await renderUploads(rng.key);
    expect(await screen.findByRole("button", { name: "Delete upload" })).toBeTruthy();
    expect(screen.queryByText("50%")).toBeNull();
  });

  it("should cancel an upload by deleting its status", async () => {
    const rng = await createRange();
    const upload = await createUpload(rng, "loading");
    await renderUploads(rng.key);
    fireEvent.click(await screen.findByRole("button", { name: "Cancel upload" }));
    await waitFor(async () =>
      expect(await client.statuses.retrieve({ key: [upload.key] })).toHaveLength(0),
    );
  });

  it("should delete a finished upload by deleting its status", async () => {
    const rng = await createRange();
    const upload = await createUpload(rng, "success");
    await renderUploads(rng.key);
    fireEvent.click(await screen.findByRole("button", { name: "Delete upload" }));
    await waitFor(async () =>
      expect(await client.statuses.retrieve({ key: [upload.key] })).toHaveLength(0),
    );
  });

  it("should show the description of an upload under it", async () => {
    const rng = await createRange();
    await createUpload(rng, "error", [], "Sift rejected the request.");
    await renderUploads(rng.key);
    expect(await screen.findByText("Sift rejected the request.")).toBeTruthy();
  });

  it("should show code in the description of an upload as code", async () => {
    const rng = await createRange();
    await createUpload(rng, "error", [], "Check `SIFT_API_KEY`.");
    await renderUploads(rng.key);
    expect((await screen.findByText("SIFT_API_KEY")).tagName).toBe("CODE");
  });

  it("should show an upload that starts while the section is open", async () => {
    const rng = await createRange();
    await createUpload(rng, "success");
    await renderUploads(rng.key);
    expect(await screen.findAllByText("stand")).toHaveLength(1);
    await createUpload(rng, "loading");
    await waitFor(() => expect(screen.getAllByText("stand")).toHaveLength(2));
  });

  it("should drop an upload that is deleted elsewhere", async () => {
    const rng = await createRange();
    const upload = await createUpload(rng, "success");
    await renderUploads(rng.key);
    expect(await screen.findByText("stand")).toBeTruthy();
    await client.statuses.delete(upload.key);
    await waitFor(() => expect(screen.queryByText("stand")).toBeNull());
  });

  it("should not show the uploads of another range", async () => {
    const rng = await createRange();
    await createUpload(rng, "success");
    const other = await createRange();
    await createUpload(other, "loading");
    await renderUploads(rng.key);
    expect(await screen.findAllByText("stand")).toHaveLength(1);
    expect(screen.queryByText("50%")).toBeNull();
  });

  it("should not show the progress of a finished upload", async () => {
    const rng = await createRange();
    await createUpload(rng, "success");
    await renderUploads(rng.key);
    expect(await screen.findByRole("button", { name: "Delete upload" })).toBeTruthy();
    expect(screen.queryByText("50%")).toBeNull();
  });
});
