// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { track } from "@/components/version/links";

const ORIGIN = "https://next.docs.synnaxlabs.com";

describe("track", () => {
  it("should drag the link with a query that changed after the page loaded", () => {
    track(".tracked");
    const a = document.createElement("a");
    a.className = "tracked";
    a.dataset.origin = ORIGIN;
    a.href = `${ORIGIN}/`;
    document.body.append(a);
    const before = `${location.pathname}${location.search}${location.hash}`;
    history.replaceState(null, "", "/reference/");
    document.dispatchEvent(new Event("astro:page-load"));
    history.replaceState(null, "", "/reference/?platform=windows#install");
    const dataTransfer = new DataTransfer();
    a.dispatchEvent(new DragEvent("dragstart", { bubbles: true, dataTransfer }));
    history.replaceState(null, "", before);
    const want = `${ORIGIN}/reference/?platform=windows#install`;
    expect(a.href).toEqual(want);
    expect(dataTransfer.getData("text/uri-list")).toEqual(want);
    expect(dataTransfer.getData("text/plain")).toEqual(want);
  });
});
