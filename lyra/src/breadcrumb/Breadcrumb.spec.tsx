// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Breadcrumb } from "@/breadcrumb";

describe("Breadcrumb", () => {
  describe("Breadcrumb", () => {
    it("should render a breadcrumb with a single segment", () => {
      const c = render(
        <Breadcrumb.Breadcrumb>
          <Breadcrumb.Segment>Home</Breadcrumb.Segment>
        </Breadcrumb.Breadcrumb>,
      );
      expect(c.getByText("Home")).toBeTruthy();
    });
    it("should render a breadcrumb with multiple segments", () => {
      const c = render(
        <Breadcrumb.Breadcrumb>
          <Breadcrumb.Segment>Home</Breadcrumb.Segment>
          <Breadcrumb.Segment>Settings</Breadcrumb.Segment>
          <Breadcrumb.Segment>Profile</Breadcrumb.Segment>
        </Breadcrumb.Breadcrumb>,
      );
      expect(c.getByText("Home")).toBeTruthy();
      expect(c.getByText("Settings")).toBeTruthy();
      expect(c.getByText("Profile")).toBeTruthy();
      expect(c.container.querySelectorAll(".lyra-icon--caret-right")).toHaveLength(2);
    });
    it("should not lead with a separator when the first child is omitted", () => {
      const hidden = false as boolean;
      const c = render(
        <Breadcrumb.Breadcrumb>
          {hidden && <Breadcrumb.Segment>Home</Breadcrumb.Segment>}
          <Breadcrumb.Segment>Settings</Breadcrumb.Segment>
          <Breadcrumb.Segment>Profile</Breadcrumb.Segment>
        </Breadcrumb.Breadcrumb>,
      );
      expect(c.container.querySelectorAll(".lyra-icon--caret-right")).toHaveLength(1);
    });
    it("should not render an empty string child as a segment", () => {
      const label = "" as string;
      const c = render(
        <Breadcrumb.Breadcrumb>
          {label && <Breadcrumb.Segment>{label}</Breadcrumb.Segment>}
          <Breadcrumb.Segment>Settings</Breadcrumb.Segment>
          <Breadcrumb.Segment>Profile</Breadcrumb.Segment>
        </Breadcrumb.Breadcrumb>,
      );
      expect(c.container.querySelectorAll(".lyra-icon--caret-right")).toHaveLength(1);
    });
    it("should keep its own classes when given a class name", () => {
      const c = render(
        <Breadcrumb.Breadcrumb className="custom" highlightVariant="last">
          <Breadcrumb.Segment className="segment-custom">Home</Breadcrumb.Segment>
        </Breadcrumb.Breadcrumb>,
      );
      const root = c.container.firstElementChild as HTMLElement;
      expect(root.classList).toContain("custom");
      expect(root.classList).toContain("lyra-breadcrumb");
      expect(root.classList).toContain("lyra-breadcrumb--highlight-last");
      const segment = c.getByText("Home");
      expect(segment.classList).toContain("segment-custom");
      expect(segment.classList).toContain("lyra-breadcrumb__segment");
    });
  });
  describe("mapURLSegments", () => {
    it("should map URL segments correctly", () => {
      const segments = Breadcrumb.mapURLSegments(
        "home/settings/profile",
        ({ href, segment }) => (
          <Breadcrumb.Segment key={href} href={`/${href}`}>
            {segment}
          </Breadcrumb.Segment>
        ),
      );
      expect(segments).toHaveLength(3);

      const c = render(<Breadcrumb.Breadcrumb>{segments}</Breadcrumb.Breadcrumb>);
      const links = c.getAllByRole("link");
      expect(links).toHaveLength(3);
      expect(mustAt(links, 0).getAttribute("href")).toBe("/home");
      expect(mustAt(links, 1).getAttribute("href")).toBe("/home/settings");
      expect(mustAt(links, 2).getAttribute("href")).toBe("/home/settings/profile");
    });
  });
});
