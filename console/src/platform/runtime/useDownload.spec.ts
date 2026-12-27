// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({
  engine: "web",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

vi.mock("@tauri-apps/plugin-dialog", () => ({ save: vi.fn() }));
vi.mock("@tauri-apps/plugin-fs", () => ({ writeFile: vi.fn() }));

import { Status } from "@synnaxlabs/lyra/status";
import { save } from "@tauri-apps/plugin-dialog";
import { writeFile } from "@tauri-apps/plugin-fs";
import { act } from "@testing-library/react";

import { Runtime } from "@/platform/runtime";
import {
  captureBrowserDownloads,
  type CapturedDownloads,
  fakeSaveFileHandle,
  installSaveFilePicker,
  MOCK_OBJECT_URL,
  renderHookWithConsole,
} from "@/testutil";

const saveMock = vi.mocked(save);
const writeFileMock = vi.mocked(writeFile);

const BYTES = new Uint8Array([1, 2, 3]);

const createStream = (): ReadableStream<Uint8Array> => Runtime.toStream(BYTES);

/** A stream that fails when nobody reads it for timeout milliseconds, as the Core's. */
const createImpatientStream = (timeout: number): ReadableStream<Uint8Array> => {
  let deadline: ReturnType<typeof setTimeout>;
  return new ReadableStream<Uint8Array>(
    {
      start: (controller) => {
        deadline = setTimeout(() => controller.error(new Error("cut off")), timeout);
      },
      pull: (controller) => {
        clearTimeout(deadline);
        controller.enqueue(BYTES);
        controller.close();
      },
    },
    { highWaterMark: 0 },
  );
};

/** A stream that fails after its first bytes. */
const createCutOffStream = (): ReadableStream<Uint8Array> => {
  let sent = false;
  return new ReadableStream<Uint8Array>({
    pull: (controller) => {
      if (sent) controller.error(new Error("cut off"));
      else controller.enqueue(BYTES);
      sent = true;
    },
  });
};

const renderDownload = async () =>
  await renderHookWithConsole(() => ({
    download: Runtime.useDownload(),
    notifications: Status.useNotifications(),
  }));

describe("Runtime.useDownload", () => {
  let downloads: CapturedDownloads;

  beforeEach(() => {
    mocks.engine = "web";
    saveMock.mockReset();
    writeFileMock.mockReset();
    writeFileMock.mockResolvedValue(undefined);
    downloads = captureBrowserDownloads();
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe("showSaveFilePicker (case 1)", () => {
    it("should pipe the stream into the chosen file and report status", async () => {
      const showSaveFilePicker = vi
        .fn()
        .mockResolvedValue(fakeSaveFileHandle("chosen.csv"));
      installSaveFilePicker(showSaveFilePicker);
      const onDownloadStart = vi.fn();
      const { result } = await renderDownload();
      await act(async () => {
        await result.current.download({
          open: async () => createStream(),
          name: "data",
          extension: "csv",
          onDownloadStart,
        });
      });
      expect(showSaveFilePicker).toHaveBeenCalledWith({
        suggestedName: "data.csv",
      });
      expect(onDownloadStart).toHaveBeenCalledTimes(1);
      const { statuses } = result.current.notifications;
      expect(
        statuses.map(({ variant, name, message, description }) => ({
          variant,
          name,
          message,
          description,
        })),
      ).toEqual(
        expect.arrayContaining([
          {
            variant: "info",
            name: "data",
            message: "Downloading file",
            description: "Saving to `chosen.csv`.",
          },
          {
            variant: "success",
            name: "data",
            message: "Downloaded file",
            description: "Saved to `chosen.csv`.",
          },
        ]),
      );
    });

    it("should request nothing and stay silent when the user aborts", async () => {
      const open = vi.fn(async () => createStream());
      installSaveFilePicker(
        vi.fn().mockRejectedValue(new DOMException("aborted", "AbortError")),
      );
      const { result } = await renderDownload();
      await act(async () => {
        await result.current.download({ open, name: "data", extension: "csv" });
      });
      expect(open).not.toHaveBeenCalled();
      expect(result.current.notifications.statuses).toHaveLength(0);
    });

    it("should request nothing and rethrow non-abort picker errors", async () => {
      installSaveFilePicker(vi.fn().mockRejectedValue(new Error("disk on fire")));
      const open = vi.fn(async () => createStream());
      const { result } = await renderDownload();
      await act(async () => {
        await expect(
          result.current.download({ open, name: "data", extension: "csv" }),
        ).rejects.toThrow("disk on fire");
      });
      expect(open).not.toHaveBeenCalled();
    });

    it("should save the whole file when the dialog outlasts the deadline of the Core", async () => {
      const picked = Promise.withResolvers<FileSystemFileHandle>();
      installSaveFilePicker(vi.fn(() => picked.promise));
      const saved: Uint8Array[] = [];
      const writable = new WritableStream<Uint8Array>({
        write: (chunk) => void saved.push(chunk),
      });
      const { result } = await renderDownload();
      await act(async () => {
        const done = result.current.download({
          open: async () => createImpatientStream(20),
          name: "data",
          extension: "csv",
        });
        await new Promise((resolve) => setTimeout(resolve, 60));
        picked.resolve(fakeSaveFileHandle("chosen.csv", writable));
        await done;
      });
      expect(saved).toEqual([BYTES]);
    });

    it.each([
      [
        "the Core refuses the request",
        async () => await Promise.reject(new Error("access denied")),
        "access denied",
      ],
      ["the Core cuts off the stream", async () => createCutOffStream(), "cut off"],
    ])("should say that the file is empty when %s", async (_, open, cause) => {
      const aborted = vi.fn();
      const writable = new WritableStream<Uint8Array>({ abort: aborted });
      installSaveFilePicker(
        vi.fn().mockResolvedValue(fakeSaveFileHandle("chosen.csv", writable)),
      );
      const { result } = await renderDownload();
      await act(async () => {
        await expect(
          result.current.download({ open, name: "data", extension: "csv" }),
        ).rejects.toMatchObject({
          message: "`chosen.csv` is empty, because the download failed",
          cause: { message: cause },
        });
      });
      expect(aborted).toHaveBeenCalledTimes(1);
    });

    it("should request nothing when the file does not open for writing", async () => {
      const handle = fakeSaveFileHandle("chosen.csv");
      vi.spyOn(handle, "createWritable").mockRejectedValue(new Error("denied"));
      installSaveFilePicker(vi.fn().mockResolvedValue(handle));
      const open = vi.fn(async () => createStream());
      const { result } = await renderDownload();
      await act(async () => {
        await expect(
          result.current.download({ open, name: "data", extension: "csv" }),
        ).rejects.toMatchObject({ cause: { message: "denied" } });
      });
      expect(open).not.toHaveBeenCalled();
    });
  });

  describe("tauri stream writer (case 2)", () => {
    it("should save via dialog and write the stream to disk", async () => {
      const { result } = await renderDownload();
      mocks.engine = "tauri";
      saveMock.mockResolvedValue("/home/user/data.csv");
      const stream = createStream();
      await act(async () => {
        await result.current.download({
          open: async () => stream,
          name: "data",
          extension: "csv",
        });
      });
      expect(saveMock).toHaveBeenCalledWith({
        title: "Download data",
        defaultPath: "data.csv",
        filters: [{ name: "CSV", extensions: ["csv"] }],
      });
      expect(writeFileMock).toHaveBeenCalledWith("/home/user/data.csv", stream);
      const { statuses } = result.current.notifications;
      expect(
        statuses.map(({ variant, name, message, description }) => ({
          variant,
          name,
          message,
          description,
        })),
      ).toEqual(
        expect.arrayContaining([
          {
            variant: "info",
            name: "data",
            message: "Downloading file",
            description: "Saving to `/home/user/data.csv`.",
          },
          {
            variant: "success",
            name: "data",
            message: "Downloaded file",
            description: "Saved to `/home/user/data.csv`.",
          },
        ]),
      );
    });

    it("should title the dialog with the raw name and sanitize the filename", async () => {
      const { result } = await renderDownload();
      mocks.engine = "tauri";
      saveMock.mockResolvedValue("/home/user/new_ group_.zip");
      await act(async () => {
        await result.current.download({
          open: async () => createStream(),
          name: "new: group?",
          extension: "zip",
        });
      });
      expect(saveMock).toHaveBeenCalledWith({
        title: "Download new: group?",
        defaultPath: "new_ group_.zip",
        filters: [{ name: "ZIP", extensions: ["zip"] }],
      });
    });

    it("should say that the file may be incomplete when the write fails", async () => {
      const { result } = await renderDownload();
      mocks.engine = "tauri";
      saveMock.mockResolvedValue("/home/user/data.csv");
      writeFileMock.mockRejectedValue("no space left on device");
      const canceled = vi.fn();
      const stream = new ReadableStream<Uint8Array>({ cancel: canceled });
      await act(async () => {
        await expect(
          result.current.download({
            open: async () => stream,
            name: "data",
            extension: "csv",
          }),
        ).rejects.toMatchObject({
          message:
            "`/home/user/data.csv` may be incomplete, because the download failed",
          cause: { message: '"no space left on device"' },
        });
      });
      expect(canceled).toHaveBeenCalledTimes(1);
      const { statuses } = result.current.notifications;
      expect(statuses.map(({ message }) => message)).toEqual(["Downloading file"]);
    });

    it("should not write the file when the Core refuses the request", async () => {
      const { result } = await renderDownload();
      mocks.engine = "tauri";
      saveMock.mockResolvedValue("/home/user/data.csv");
      await act(async () => {
        await expect(
          result.current.download({
            open: async () => await Promise.reject(new Error("access denied")),
            name: "data",
            extension: "csv",
          }),
        ).rejects.toThrow("access denied");
      });
      expect(writeFileMock).not.toHaveBeenCalled();
      expect(result.current.notifications.statuses).toHaveLength(0);
    });

    it("should request nothing when the save dialog is dismissed", async () => {
      const { result } = await renderDownload();
      mocks.engine = "tauri";
      saveMock.mockResolvedValue(null);
      const open = vi.fn(async () => createStream());
      await act(async () => {
        await result.current.download({ open, name: "data", extension: "csv" });
      });
      expect(open).not.toHaveBeenCalled();
      expect(writeFileMock).not.toHaveBeenCalled();
      expect(result.current.notifications.statuses).toHaveLength(0);
    });
  });

  describe("in-memory browser fallback (case 3)", () => {
    it("should buffer the stream to a blob and download it", async () => {
      const { result } = await renderDownload();
      await act(async () => {
        await result.current.download({
          open: async () => createStream(),
          name: "data",
          extension: "csv",
        });
      });
      expect(downloads.blobs).toHaveLength(1);
      expect(downloads.anchors).toHaveLength(1);
      expect(downloads.anchors[0].download).toBe("data.csv");
      expect(downloads.revoked).toEqual([MOCK_OBJECT_URL]);
      const { statuses } = result.current.notifications;
      expect(
        statuses.map(({ variant, name, message, description }) => ({
          variant,
          name,
          message,
          description,
        })),
      ).toEqual(
        expect.arrayContaining([
          {
            variant: "info",
            name: "data",
            message: "Downloading file",
            description: "Saving to Downloads.",
          },
          {
            variant: "success",
            name: "data",
            message: "Downloaded file",
            description: "Saved to Downloads.",
          },
        ]),
      );
    });
  });

  describe("canStreamDownload", () => {
    it("should be true when the browser has a save picker", () => {
      installSaveFilePicker(async () => fakeSaveFileHandle("data.csv"));
      expect(Runtime.canStreamDownload()).toBe(true);
    });

    it("should be true in Tauri", () => {
      mocks.engine = "tauri";
      expect(Runtime.canStreamDownload()).toBe(true);
    });

    it("should be false when the download loads the file into memory", () => {
      expect(Runtime.canStreamDownload()).toBe(false);
    });
  });
});
