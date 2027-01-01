// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({
  engine: "web",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

vi.mock("@tauri-apps/api/path", () => ({ sep: vi.fn(() => "/") }));
vi.mock("@tauri-apps/plugin-dialog", () => ({ open: vi.fn() }));
vi.mock("@tauri-apps/plugin-fs", () => ({
  readDir: vi.fn(),
  readFile: vi.fn(),
  readTextFile: vi.fn(),
}));

import { open } from "@tauri-apps/plugin-dialog";
import { readDir, readFile } from "@tauri-apps/plugin-fs";

import { Runtime } from "@/platform/runtime";
import {
  fakePickedFile,
  type FilePickerInterceptor,
  interceptFilePicker,
} from "@/testutil";

const openMock = vi.mocked(open);
const readDirMock = vi.mocked(readDir);
const readFileMock = vi.mocked(readFile);

let picker: FilePickerInterceptor;

describe("Runtime files", () => {
  beforeEach(() => {
    mocks.engine = "web";
    for (const m of [openMock, readDirMock, readFileMock]) m.mockReset();
    picker = interceptFilePicker();
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe("pickFiles (browser)", () => {
    it("should map the selected file into path/read handles", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: "json" });
      picker.selectFiles([fakePickedFile("manifest.json", "{}")]);
      const result = await p;
      assertDefined(result);
      expect(result.path).toBe("manifest.json");
      const decoded = new TextDecoder().decode(
        await Runtime.toBytes(await result.read()),
      );
      expect(decoded).toBe("{}");
    });

    it("should return null when no files are selected", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: "json" });
      picker.selectFiles([]);
      await expect(p).resolves.toBeNull();
    });

    it("should return null when the picker is cancelled", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: "json" });
      picker.cancel();
      await expect(p).resolves.toBeNull();
    });

    it("should map every selected file when multiple", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: "json", multiple: true });
      picker.selectFiles([
        fakePickedFile("a.json", "1"),
        fakePickedFile("b.json", "2"),
      ]);
      const result = await p;
      assertDefined(result);
      expect(result.map((f) => f.path)).toEqual(["a.json", "b.json"]);
    });

    it("should keep a selection that arrives long after the focus returns", async () => {
      vi.useFakeTimers();
      try {
        const p = Runtime.pickFiles({ title: "Pick", extension: "json" });
        window.dispatchEvent(new Event("focus"));
        await vi.advanceTimersByTimeAsync(TimeSpan.minutes(1).milliseconds);
        picker.selectFiles([fakePickedFile("slow.json", "{}")]);
        const result = await p;
        assertDefined(result);
        expect(result.path).toBe("slow.json");
      } finally {
        vi.useRealTimers();
      }
    });

    it("should build the accept attribute from the extension", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: "json", multiple: true });
      const input = picker.lastInput();
      expect(input.accept).toBe(".json");
      expect(input.multiple).toBe(true);
      picker.cancel();
      await p;
    });

    it("should accept every extension in a list", async () => {
      const p = Runtime.pickFiles({ title: "Pick", extension: ["dbc", "csv"] });
      expect(picker.lastInput().accept).toBe(".dbc,.csv");
      picker.cancel();
      await p;
    });
  });

  describe("pickFiles (tauri)", () => {
    beforeEach(() => {
      mocks.engine = "tauri";
    });

    it("should return null when the dialog is cancelled", async () => {
      openMock.mockResolvedValue(null);
      await expect(
        Runtime.pickFiles({ title: "Pick", extension: "json" }),
      ).resolves.toBeNull();
    });

    it("should resolve a single selected path to its basename", async () => {
      openMock.mockResolvedValue("/tmp/data/config.json");
      readFileMock.mockResolvedValue(new Uint8Array([1]));
      const result = await Runtime.pickFiles({ title: "Pick", extension: "json" });
      assertDefined(result);
      expect(result.path).toBe("config.json");
      await result.read();
      expect(readFileMock).toHaveBeenCalledWith("/tmp/data/config.json");
    });

    it("should resolve multiple selected paths", async () => {
      openMock.mockResolvedValue(["/a/one.json", "/b/two.json"]);
      const result = await Runtime.pickFiles({
        title: "Pick",
        extension: "json",
        multiple: true,
      });
      assertDefined(result);
      expect(result.map((f) => f.path)).toEqual(["one.json", "two.json"]);
    });

    it("should filter the dialog on every extension in a list", async () => {
      openMock.mockResolvedValue(null);
      await Runtime.pickFiles({ title: "Pick", extension: ["dbc", "csv"] });
      expect(openMock).toHaveBeenCalledWith(
        expect.objectContaining({
          filters: [{ name: "DBC, CSV", extensions: ["dbc", "csv"] }],
        }),
      );
    });

    it("should return null when the dialog resolves an empty array", async () => {
      openMock.mockResolvedValue([]);
      await expect(
        Runtime.pickFiles({ title: "Pick", extension: "json" }),
      ).resolves.toBeNull();
    });
  });

  describe("pickDirectory (tauri)", () => {
    beforeEach(() => {
      mocks.engine = "tauri";
    });

    it("should return null when cancelled", async () => {
      openMock.mockResolvedValue(null);
      await expect(Runtime.pickDirectory({ title: "Pick" })).resolves.toBeNull();
    });

    it("should return null when the dialog resolves an array", async () => {
      openMock.mockResolvedValue(["/a", "/b"]);
      await expect(Runtime.pickDirectory({ title: "Pick" })).resolves.toBeNull();
    });

    it("should collect files recursively with relative paths", async () => {
      // The dialog plugin opens subfolders to the file plugin only when it is asked to.
      let recursive = false;
      openMock.mockImplementation(async (options) => {
        recursive = options?.recursive ?? false;
        return "/tmp/project";
      });
      readDirMock.mockImplementation(async (path) => {
        if (path !== "/tmp/project" && !recursive)
          throw new Error(`forbidden path: ${path.toString()}`);
        return path === "/tmp/project"
          ? [
              { name: "a.json", isFile: true, isDirectory: false, isSymlink: false },
              { name: "nested", isFile: false, isDirectory: true, isSymlink: false },
              { name: "link", isFile: false, isDirectory: false, isSymlink: true },
            ]
          : [{ name: "b.json", isFile: true, isDirectory: false, isSymlink: false }];
      });
      readFileMock.mockResolvedValue(new Uint8Array([1]));
      const result = await Runtime.pickDirectory({ title: "Pick" });
      assertDefined(result);
      expect(result.name).toBe("project");
      expect(result.files.map((f) => f.path)).toEqual(["a.json", "nested/b.json"]);
      await result.files[0].read();
      expect(readFileMock).toHaveBeenCalledWith("/tmp/project/a.json");
      await result.files[1].read();
      expect(readFileMock).toHaveBeenCalledWith("/tmp/project/nested/b.json");
    });
  });

  describe("pickDirectory (browser)", () => {
    it("should keep a folder that arrives long after the focus returns", async () => {
      vi.useFakeTimers();
      try {
        const p = Runtime.pickDirectory({ title: "Pick" });
        window.dispatchEvent(new Event("focus"));
        await vi.advanceTimersByTimeAsync(TimeSpan.minutes(1).milliseconds);
        picker.selectFiles([fakePickedFile("slow.json", "{}", "large/slow.json")]);
        const result = await p;
        assertDefined(result);
        expect(result.name).toBe("large");
      } finally {
        vi.useRealTimers();
      }
    });

    it("should derive the root name and relative paths", async () => {
      const p = Runtime.pickDirectory({ title: "Pick" });
      expect(picker.lastInput().webkitdirectory).toBe(true);
      picker.selectFiles([
        fakePickedFile("foo.json", "1", "myroot/foo.json"),
        fakePickedFile("bar.json", "2", "myroot/sub/bar.json"),
      ]);
      const result = await p;
      assertDefined(result);
      expect(result.name).toBe("myroot");
      expect(result.files.map((f) => f.path)).toEqual(["foo.json", "sub/bar.json"]);
    });

    it("should return null when nothing is selected", async () => {
      const p = Runtime.pickDirectory({ title: "Pick" });
      picker.selectFiles([]);
      await expect(p).resolves.toBeNull();
    });

    it("should return null when cancelled", async () => {
      const p = Runtime.pickDirectory({ title: "Pick" });
      picker.cancel();
      await expect(p).resolves.toBeNull();
    });
  });
});
