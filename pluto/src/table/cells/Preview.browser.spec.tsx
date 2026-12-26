// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";

const { Preview, REGISTRY } = Table.Cell;

const VARIANTS = Object.values(REGISTRY).map(({ key }) => key);

describe("Cell.Preview", () => {
  const renderPreviews = async (): Promise<HTMLElement[]> => {
    const { container } = await renderThemed(
      <>
        {VARIANTS.map((variant) => (
          <Preview key={variant} variant={variant} />
        ))}
      </>,
    );
    return [...container.querySelectorAll<HTMLElement>(".pluto-table-cell-preview")];
  };

  it("should draw every type of cell inside boxes of one size", async () => {
    const previews = await renderPreviews();
    expect(previews).toHaveLength(VARIANTS.length);
    const [first] = previews.map((el) => box.construct(el));
    previews.forEach((el) => {
      const outer = box.construct(el);
      expect(box.dims(outer)).toEqual(box.dims(first));
      const [child] = el.children;
      assertDefined(child);
      expect(box.contains(outer, box.construct(child))).toBe(true);
    });
  });

  it("should take no focus and no press", async () => {
    const previews = await renderPreviews();
    expect(previews.map((el) => el.inert)).toEqual(VARIANTS.map(() => true));
  });
});
