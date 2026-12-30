// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Project } from "@/session/project";

describe("project slice", () => {
  const selected = "00000000-0000-0000-0000-000000000001";

  describe("select", () => {
    it("should set the selected project", () => {
      const next = Project.reducer(Project.ZERO_SLICE_STATE, Project.select(selected));
      expect(next.selected).toEqual(selected);
    });
  });

  describe("clearSelection", () => {
    it("should clear the selected project", () => {
      const next = Project.reducer(
        { ...Project.ZERO_SLICE_STATE, selected },
        Project.clearSelected(),
      );
      expect(next.selected).toBeUndefined();
    });
  });

  describe("remove", () => {
    it("should clear the selected project when it is removed", () => {
      const next = Project.reducer(
        { ...Project.ZERO_SLICE_STATE, selected },
        Project.remove([selected]),
      );
      expect(next.selected).toBeUndefined();
    });

    it("should keep the selected project when another is removed", () => {
      const next = Project.reducer(
        { ...Project.ZERO_SLICE_STATE, selected },
        Project.remove(["00000000-0000-0000-0000-000000000002"]),
      );
      expect(next.selected).toEqual(selected);
    });
  });

  describe("setGlobalOpen", () => {
    const open = (toolbar: string, open: boolean) =>
      Project.setGlobalOpen({ toolbar, open });

    it("should open and close the section of one toolbar only", () => {
      const both = [open("channel", true), open("device", true)].reduce(
        Project.reducer,
        Project.ZERO_SLICE_STATE,
      );
      expect(both.globalOpen).toEqual(["channel", "device"]);
      const next = Project.reducer(both, open("channel", false));
      expect(next.globalOpen).toEqual(["device"]);
    });

    it("should hold a toolbar once when its section opens twice", () => {
      const next = [open("channel", true), open("channel", true)].reduce(
        Project.reducer,
        Project.ZERO_SLICE_STATE,
      );
      expect(next.globalOpen).toEqual(["channel"]);
    });

    it("should read state from before the section as closed", () => {
      const { globalOpen: _, ...stored } = Project.ZERO_SLICE_STATE;
      expect(Project.sliceStateZ.parse(stored).globalOpen).toEqual([]);
    });
  });
});
