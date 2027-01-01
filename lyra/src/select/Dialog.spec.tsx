// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Select } from "@/select";

interface ModeProps {
  value?: string;
}

const Mode = ({ value }: ModeProps): ReactElement => (
  <Select.Simple<string> value={value} onChange={vi.fn()} resourceName="mode">
    <Select.Item itemKey="auto">Automatic</Select.Item>
    <Select.Item itemKey="hand">Manual</Select.Item>
  </Select.Simple>
);

describe("Select.Dialog", () => {
  afterEach(() => vi.restoreAllMocks());

  describe("closed", () => {
    it("should add no listeners off the page for each select after the first", () => {
      render(<Mode />).unmount();
      const add = vi.spyOn(EventTarget.prototype, "addEventListener");
      const { container } = render(
        Array.from({ length: 20 }, (_, i) => <Mode key={i} />),
      );
      expect(within(container).getAllByRole("button")).toHaveLength(20);
      const offPage = add.mock.contexts.filter(
        (target) => target instanceof Node && !target.isConnected,
      );
      expect(offPage).toHaveLength(0);
    });

    it("should keep the label of a select when another select unmounts", () => {
      const first = render(<Mode value="auto" />);
      const second = render(<Mode value="auto" />);
      first.unmount();
      expect(second.getByText("Automatic")).toBeTruthy();
      second.rerender(<Mode value="hand" />);
      expect(second.getByText("Manual")).toBeTruthy();
      expect(second.queryByText("Automatic")).toBeNull();
    });
  });
});
