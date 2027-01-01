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
  sift,
  type status,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createScanTask, createSiftEnvironment } from "@/feature/sift/testutil";
import { Modals } from "@/platform/modals";
import { createTestRange } from "@/platform/range/testutil";
import { answerNextCommand } from "@/platform/task/testutil";
import { CaptureStatuses, createConsoleWrapper } from "@/testutil";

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

// An upload that failed, on an environment whose scan task the spec answers.
const createFailedUpload = async (rng: ranger.Range) => {
  const { rack, scan } = await createScanTask(client);
  const dev = await createSiftEnvironment(client, { rack: rack.key });
  const { details, ...rest } = await createUpload(rng, "error");
  const upload = await client.statuses.set<typeof sift.uploadDetailsZ>({
    ...rest,
    details: { ...details, device: dev.key },
  });
  return { scan, dev, upload };
};

// Renders the uploads of the range, and returns the statuses they raise.
const renderUploads = async (
  rangeKey: ranger.Key,
): Promise<() => Status.NotificationSpec[]> => {
  let statuses: Status.NotificationSpec[] = [];
  const { wrapper } = await createConsoleWrapper({ client });
  render(
    <>
      <Sift.Range.Uploads rangeKey={rangeKey} />
      <Modals.Stack />
      <CaptureStatuses onStatuses={(s) => (statuses = s)} />
    </>,
    { wrapper },
  );
  return () => statuses;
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

  it("should queue a failed upload again with the same details", async () => {
    const rng = await createRange();
    const { scan, dev, upload } = await createFailedUpload(rng);
    const statuses = await renderUploads(rng.key);
    const again = await screen.findByRole("button", { name: "Upload again" });
    const { answered } = await answerNextCommand(client, scan, {
      type: sift.UPLOAD_COMMAND_TYPE,
      data: { status: "sift_upload:5c1e7a0b-2d3f-4e6a-8b9c-0d1e2f3a4b5c" },
    });
    fireEvent.click(again);
    expect(again.getAttribute("aria-disabled")).toBe("true");
    expect((await answered).args).toEqual({
      environment: dev.key,
      range: rng.key,
      channels: upload.details.channels,
      asset: "stand",
    });
    await waitFor(() =>
      expect(statuses().map((s) => s.message)).toEqual(["Queued upload to Sift"]),
    );
    await waitFor(() => expect(again.getAttribute("aria-disabled")).toBeNull());
    expect(await client.statuses.retrieve({ key: [upload.key] })).toHaveLength(1);
  });

  it("should report a rejected repeat", async () => {
    const rng = await createRange();
    const { scan } = await createFailedUpload(rng);
    const statuses = await renderUploads(rng.key);
    const again = await screen.findByRole("button", { name: "Upload again" });
    const { answered } = await answerNextCommand(client, scan, {
      type: sift.UPLOAD_COMMAND_TYPE,
      variant: "error",
      message: "Failed to upload to Sift",
      description: "range has no data",
    });
    fireEvent.click(again);
    await answered;
    await waitFor(() => expect(again.getAttribute("aria-disabled")).toBeNull());
    expect(statuses()).toMatchObject([
      {
        variant: "error",
        name: rng.name,
        message: "Failed to upload to Sift",
        description: "range has no data",
      },
    ]);
  });

  it("should report a repeat whose environment was deleted", async () => {
    const rng = await createRange();
    const { dev } = await createFailedUpload(rng);
    await client.sift.environments.delete(dev.key);
    const statuses = await renderUploads(rng.key);
    fireEvent.click(await screen.findByRole("button", { name: "Upload again" }));
    await waitFor(() =>
      expect(statuses()).toMatchObject([
        {
          variant: "error",
          name: rng.name,
          message: "Failed to upload to Sift",
          description: expect.stringContaining("Found no Sift environment"),
        },
      ]),
    );
  });

  it.each(["loading", "warning", "success"] as const)(
    "should not offer to repeat an upload with the variant %s",
    async (variant) => {
      const rng = await createRange();
      await createUpload(rng, variant);
      await renderUploads(rng.key);
      expect(
        await screen.findByRole("button", { name: /(Cancel|Delete) upload/ }),
      ).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();
    },
  );

  it("should not offer to repeat a failed upload with no channels", async () => {
    const rng = await createRange();
    await createUpload(rng, "error", []);
    await renderUploads(rng.key);
    expect(await screen.findByRole("button", { name: "Delete upload" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();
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
    expect((await screen.findByRole("code")).textContent).toBe("SIFT_API_KEY");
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
