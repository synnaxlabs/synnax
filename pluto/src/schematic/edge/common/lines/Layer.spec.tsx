// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { render } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const drawOf = (variant: string): "tube" | "jacketed" =>
  variant === "jacketed" ? "jacketed" : "tube";

const line = (
  key: string,
  variant: string,
  points: Array<{ x: number; y: number }>,
): Lines.Line => ({
  key,
  points,
  bridges: [],
  gaps: [],
  variant,
  strokeWidth: 2,
  width: variant === "jacketed" ? Lines.jacketWidth(2) : Lines.tubeWidth(2),
  tubular: true,
  labels: [],
});

describe("Drawing", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const draw = (lines: Lines.Line[]): SVGElement =>
    render(
      <svg>
        <Lines.Drawing lines={lines} drawOf={drawOf} />
      </svg>,
      { wrapper },
    ).container.querySelector("svg") as SVGElement;

  const widths = (svg: SVGElement): number[] =>
    Array.from(svg.querySelectorAll("path[stroke-width]")).map((el) =>
      Number(el.getAttribute("stroke-width")),
    );

  const radii = (svg: SVGElement): number[] =>
    Array.from(svg.querySelectorAll("circle")).map((el) =>
      Number(el.getAttribute("r")),
    );

  const across = [
    { x: 0, y: 20 },
    { x: 200, y: 20 },
  ];

  it("should draw a pipe as a wall and a core", () => {
    expect(widths(draw([line("a", "pipe", across)]))).toEqual([10, 7]);
  });

  it("should draw a jacketed line as a pipe inside a jacket", () => {
    expect(widths(draw([line("a", "jacketed", across)]))).toEqual([19, 16, 10, 7]);
  });

  it("should join the jackets of jacketed lines where they meet", () => {
    const svg = draw([
      line("a", "jacketed", across),
      line("b", "jacketed", [
        { x: 200, y: 20 },
        { x: 200, y: 200 },
      ]),
    ]);
    expect(radii(svg)).toEqual([9.5, 8, 5, 3.5]);
  });
});
