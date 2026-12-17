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

import { Input } from "@/input";

describe("Input.Boolean", () => {
  it("should call onChange on a primary click", () => {
    const onChange = vi.fn();
    const { getByRole } = render(<Input.Switch value={false} onChange={onChange} />);
    fireEvent.click(getByRole("checkbox"));
    expect(onChange).toHaveBeenCalledWith(true);
  });

  it("should cancel a secondary-button click so the value cannot flip", () => {
    const onChange = vi.fn();
    const { getByRole } = render(<Input.Switch value={false} onChange={onChange} />);
    const proceeded = fireEvent(
      getByRole("checkbox"),
      new MouseEvent("auxclick", { button: 2, bubbles: true, cancelable: true }),
    );
    expect(proceeded).toBe(false);
    expect(onChange).not.toHaveBeenCalled();
  });

  describe("Enter", () => {
    it("should toggle a focused switch", () => {
      const onChange = vi.fn();
      const { getByRole } = render(<Input.Switch value onChange={onChange} />);
      fireEvent.keyDown(getByRole("checkbox"), { key: "Enter" });
      expect(onChange).toHaveBeenCalledWith(false);
    });

    it("should not submit the form that holds the switch", () => {
      const onSubmit = vi.fn();
      const onFormKeyDown = vi.fn();
      const { getByRole } = render(
        <form onSubmit={onSubmit} onKeyDown={onFormKeyDown}>
          <Input.Switch value={false} onChange={vi.fn()} />
        </form>,
      );
      const proceeded = fireEvent.keyDown(getByRole("checkbox"), { key: "Enter" });
      expect(proceeded).toBe(false);
      expect(onFormKeyDown).not.toHaveBeenCalled();
      expect(onSubmit).not.toHaveBeenCalled();
    });

    it("should call the caller's key handler", () => {
      const onKeyDown = vi.fn();
      const { getByRole } = render(
        <Input.Switch value={false} onChange={vi.fn()} onKeyDown={onKeyDown} />,
      );
      fireEvent.keyDown(getByRole("checkbox"), { key: "Enter" });
      expect(onKeyDown).toHaveBeenCalledOnce();
    });

    it("should leave a checkbox to the browser", () => {
      const onChange = vi.fn();
      const { getByRole } = render(
        <Input.Checkbox value={false} onChange={onChange} />,
      );
      fireEvent.keyDown(getByRole("checkbox"), { key: "Enter" });
      expect(onChange).not.toHaveBeenCalled();
    });
  });
});
