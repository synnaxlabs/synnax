// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type imex, lineplot, panel, ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Export } from "@/platform/export";
import { Runtime } from "@/platform/runtime";
import {
  captureBrowserDownloads,
  type CapturedDownloads,
  fakeSaveFileHandle,
  installSaveFilePicker,
  renderHookWithConsole,
} from "@/testutil";

const client = createTestClient();

let downloads: CapturedDownloads;

beforeEach(() => {
  downloads = captureBrowserDownloads();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("Export.use", () => {
  it("surfaces an error status and saves nothing when disconnected", async () => {
    const { result } = await renderHookWithConsole(() => ({
      run: Export.use(),
      notifications: Status.useNotifications(),
    }));
    const source = vi.fn();
    act(() => result.current.run({ source, name: "My Plot", extension: "json" }));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.some(
          (s) =>
            s.variant === "error" &&
            s.name === "My Plot" &&
            s.message === "Failed to export",
        ),
      ).toBe(true),
    );
    // The disconnected check comes before the source, so no request is made.
    expect(source).not.toHaveBeenCalled();
    expect(downloads.anchors).toHaveLength(0);
  });

  describe("left-out links", () => {
    const LINK: imex.UnnamedLink = {
      path: "projects/stand/panels/operations.json",
      record: panel.resourceID(uuid.create()),
      field: "root.tabs.0.resource",
      target: ranger.resourceID(uuid.create()),
      name: "Fill 1",
    };

    /** Renders the hook, and returns how to export a file and read the warnings. */
    const renderExport = async () => {
      const { result } = await renderHookWithConsole(
        () => ({ run: Export.use(), notifications: Status.useNotifications() }),
        { client },
      );
      const count = (variant: string) =>
        result.current.notifications.statuses.filter((s) => s.variant === variant);
      return {
        export: (...unnamed: imex.UnnamedLink[]) =>
          act(() =>
            result.current.run({
              source: async () => ({
                stream: Runtime.toStream(new Uint8Array([1])),
                unnamed,
              }),
              name: "Stand",
              extension: "zip",
            }),
          ),
        saved: () => count("success"),
        failed: () => count("error"),
        warnings: () =>
          count("warning").map(({ name, message, description }) => ({
            name,
            message,
            description,
          })),
      };
    };

    it("should list each link in one warning", async () => {
      const { export: run, warnings } = await renderExport();
      run(LINK, { ...LINK, field: "root.tabs.1.resource", name: undefined });
      await waitFor(() =>
        expect(warnings()).toEqual([
          {
            name: "Stand",
            message: "Export left out 2 links",
            description: [
              "The file cannot name these records, so an import leaves out these links, " +
                "and each panel tab that shows one.",
              "Fill 1: `root.tabs.0.resource` in `projects/stand/panels/operations.json`",
              "A record that you cannot read, or that is gone: `root.tabs.1.resource` " +
                "in `projects/stand/panels/operations.json`",
            ].join("\n"),
          },
        ]),
      );
    });

    it("should warn only for a file that leaves out a link", async () => {
      const { export: run, saved, warnings } = await renderExport();
      run();
      await waitFor(() => expect(saved()).toHaveLength(1));
      run(LINK);
      await waitFor(() => expect(warnings()).toHaveLength(1));
      expect(warnings()[0].message).toEqual("Export left out 1 link");
    });

    it("should not warn when the person cancels the save", async () => {
      const pick = vi
        .fn()
        .mockRejectedValueOnce(new DOMException("aborted", "AbortError"))
        .mockResolvedValue(fakeSaveFileHandle("stand.zip"));
      installSaveFilePicker(pick);
      const { export: run, warnings } = await renderExport();
      run(LINK);
      await waitFor(() => expect(pick).toHaveBeenCalledTimes(1));
      run(LINK, LINK);
      await waitFor(() => expect(warnings()).toHaveLength(1));
      expect(warnings()[0].message).toEqual("Export left out 2 links");
    });

    it("should not warn when the save fails", async () => {
      const full = new WritableStream<Uint8Array>({
        write: () => {
          throw new Error("disk full");
        },
      });
      installSaveFilePicker(
        vi
          .fn()
          .mockResolvedValueOnce(fakeSaveFileHandle("stand.zip", full))
          .mockResolvedValue(fakeSaveFileHandle("stand.zip")),
      );
      const { export: run, failed, warnings } = await renderExport();
      run(LINK);
      await waitFor(() => expect(failed()).toHaveLength(1));
      run(LINK, LINK);
      await waitFor(() => expect(warnings()).toHaveLength(1));
      expect(warnings()[0].message).toEqual("Export left out 2 links");
    });
  });
});

describe("Export.useResource", () => {
  it("saves the export to a file named after the resource", async () => {
    const proj = await client.projects.create({ name: uniqueName("project") });
    const plot = await client.linePlots.create({
      project: proj.key,
      name: uniqueName("plot"),
    });
    const { result } = await renderHookWithConsole(() => Export.useResource(), {
      client,
    });
    act(() => result.current(lineplot.resourceID(plot.key)));
    await waitFor(() => expect(downloads.anchors).toHaveLength(1));
    expect(downloads.anchors[0].download).toEqual(`${plot.name}.json`);
  });

  it("surfaces an error status and saves nothing when disconnected", async () => {
    const { result } = await renderHookWithConsole(() => ({
      run: Export.useResource(),
      notifications: Status.useNotifications(),
    }));
    act(() => result.current.run(lineplot.resourceID("plot-1")));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.some(
          (s) => s.variant === "error" && s.message === "Failed to export resource",
        ),
      ).toBe(true),
    );
    expect(downloads.anchors).toHaveLength(0);
  });
});
