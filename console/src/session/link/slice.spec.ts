// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Link } from "@/session/link";
import { Project } from "@/session/project";

describe("link slice", () => {
  describe("beginProjectWait", () => {
    it("should mark a link as awaiting a project selection", () => {
      const next = Link.reducer(Link.ZERO_SLICE_STATE, Link.beginProjectWait());
      expect(next.awaitingProject).toBe(true);
    });
  });

  describe("endProjectWait", () => {
    it("should clear the awaiting flag", () => {
      const next = Link.reducer(
        { ...Link.ZERO_SLICE_STATE, awaitingProject: true },
        Link.endProjectWait(),
      );
      expect(next.awaitingProject).toBe(false);
    });

    it("should clear the flag on a single end even after repeated begins", () => {
      const begun = Link.reducer(Link.ZERO_SLICE_STATE, Link.beginProjectWait());
      const again = Link.reducer(begun, Link.beginProjectWait());
      const next = Link.reducer(again, Link.endProjectWait());
      expect(next.awaitingProject).toBe(false);
    });
  });

  describe("pending", () => {
    const pending: Link.Pending = {
      project: uuid.create(),
      resource: table.resourceID(uuid.create()),
    };
    const waiting = Link.reducer(Link.ZERO_SLICE_STATE, Link.setPending(pending));

    it("should keep the pending resource while its project is selected", () => {
      const next = Link.reducer(waiting, Project.select(pending.project));
      expect(next.pending).toEqual(pending);
    });

    it("should drop the pending resource when the user selects a third project", () => {
      const next = Link.reducer(waiting, Project.select(uuid.create()));
      expect(next.pending).toBeNull();
    });

    it("should clear the pending resource", () => {
      expect(Link.reducer(waiting, Link.clearPending()).pending).toBeNull();
    });
  });
});
