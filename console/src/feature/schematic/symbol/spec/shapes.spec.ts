// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Spec } from "@/feature/schematic/symbol/spec";

const svg = (body: string): string =>
  `<svg xmlns="http://www.w3.org/2000/svg">${body}</svg>`;

const parse = (markup: string): Element =>
  new DOMParser().parseFromString(markup, "image/svg+xml").documentElement;

const namesOf = (markup: string, selectors: string[]): string[] =>
  Spec.shapesOf(parse(markup), selectors).map((s) => s.name);

describe("symbol shapes", () => {
  describe("shapesOf", () => {
    it("should name a shape from its data-name", () => {
      const markup = svg('<rect id="path4" data-name=" Inlet valve "/>');
      expect(Spec.shapesOf(parse(markup), ["#path4"])).toEqual([
        { selector: "#path4", kind: "rect", name: "Inlet valve", count: 1 },
      ]);
    });

    it("should name a shape from a meaningful id in proper-noun case", () => {
      expect(namesOf(svg('<rect id="inlet_valve"/>'), ["#inlet_valve"])).toEqual([
        "Inlet Valve",
      ]);
    });

    it("should name a shape with a tool id by its kind and number", () => {
      const markup = svg(
        '<rect id="r"/><path id="a"/><path id="path12"/><path id="Vector_2"/>',
      );
      expect(namesOf(markup, ["#path12", "#Vector_2"])).toEqual(["Path 2", "Path 3"]);
    });

    it("should name a shape from its title", () => {
      const markup = svg('<path id="path1"><title>Drain</title></path>');
      expect(namesOf(markup, ["#path1"])).toEqual(["Drain"]);
    });

    it("should name a text shape from its content", () => {
      const markup = svg('<text id="text1"> Flow </text>');
      expect(namesOf(markup, ["#text1"])).toEqual(['Text "Flow"']);
    });

    it("should return the shapes in drawing order", () => {
      const markup = svg('<rect id="first"/><rect id="second"/>');
      expect(namesOf(markup, ["#second", "#first"])).toEqual(["First", "Second"]);
    });

    it("should skip a selector that picks no shape", () => {
      expect(namesOf(svg('<rect id="seat"/>'), ["#missing", "#seat"])).toEqual([
        "Seat",
      ]);
    });

    it("should count each shape that a group draws", () => {
      const markup = svg('<g id="pump"><rect/><circle/></g>');
      expect(Spec.shapesOf(parse(markup), ["#pump"])).toEqual([
        { selector: "#pump", kind: "g", name: "Pump", count: 2 },
      ]);
    });
  });

  describe("renameShape", () => {
    it("should set the data-name of the shape", () => {
      const markup = Spec.renameShape(svg('<rect id="r1"/>'), "#r1", " Seat ");
      expect(parse(markup).querySelector("#r1")?.getAttribute("data-name")).toBe(
        "Seat",
      );
      expect(namesOf(markup, ["#r1"])).toEqual(["Seat"]);
    });

    it("should remove the data-name for an empty name", () => {
      const named = svg('<rect id="rect1" data-name="Seat"/>');
      const markup = Spec.renameShape(named, "#rect1", "  ");
      expect(parse(markup).querySelector("#rect1")?.hasAttribute("data-name")).toBe(
        false,
      );
      expect(namesOf(markup, ["#rect1"])).toEqual(["Rectangle 1"]);
    });

    it("should throw when the selector picks no shape", () => {
      expect(() =>
        Spec.renameShape(svg('<rect id="r1"/>'), "#missing", "Seat"),
      ).toThrow("no shape matches #missing");
    });
  });
});
