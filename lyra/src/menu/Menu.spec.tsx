// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Menu } from "@/menu";

describe("Menu", () => {
  it("should call only the handler of the clicked item in a record", () => {
    const rename = vi.fn();
    const remove = vi.fn();
    const c = render(
      <Menu.Menu onChange={{ rename, remove }}>
        <Menu.Item itemKey="rename">Rename</Menu.Item>
        <Menu.Item itemKey="remove">Remove</Menu.Item>
      </Menu.Menu>,
    );
    fireEvent.click(c.getByText("Rename"));
    expect(rename).toHaveBeenCalledExactlyOnceWith("rename");
    expect(remove).not.toHaveBeenCalled();
  });

  it("should ignore a click on an item with no handler in the record", () => {
    const rename = vi.fn();
    const c = render(
      <Menu.Menu onChange={{ rename }}>
        <Menu.Item itemKey="remove">Remove</Menu.Item>
      </Menu.Menu>,
    );
    fireEvent.click(c.getByText("Remove"));
    expect(rename).not.toHaveBeenCalled();
  });
});
