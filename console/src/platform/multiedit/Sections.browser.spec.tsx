// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { fireEvent, render, screen } from "@testing-library/react";
import { assert, describe, expect, it, vi } from "vitest";

import { MultiEdit } from "@/platform/multiedit";
import { renderWithConsole } from "@/testutil";

describe("NumberFormatSection", () => {
  it("should round a typed fraction to a whole precision", () => {
    const onPrecisionChange = vi.fn();
    const { getByText } = render(
      <MultiEdit.NumberFormatSection
        onNotationChange={vi.fn()}
        onPrecisionChange={onPrecisionChange}
      />,
    );
    const input = getByText("Precision")
      .closest(".lyra-input__item")
      ?.querySelector("input");
    assert(input != null);
    fireEvent.change(input, { target: { value: "2.6" } });
    fireEvent.blur(input);
    expect(onPrecisionChange).toHaveBeenLastCalledWith(3);
  });

  it("should show Mixed and select no notation for fields that differ", () => {
    const onNotationChange = vi.fn();
    const { getByText } = render(
      <MultiEdit.NumberFormatSection
        notation="scientific"
        precision={4}
        mixed={{ notation: true, precision: true }}
        onNotationChange={onNotationChange}
        onPrecisionChange={vi.fn()}
      />,
    );
    const input = getByText("Precision")
      .closest(".lyra-input__item")
      ?.querySelector("input");
    assert(input != null);
    expect(input.value).toBe("");
    expect(input.placeholder).toBe("Mixed");
    const notation = getByText("Notation").closest(".lyra-input__item");
    assert(notation != null);
    expect(notation.querySelector(".lyra--selected")).toBeNull();
  });
});

describe("StalenessSection", () => {
  const field = (): HTMLInputElement => {
    const input = screen
      .getByText("Timeout")
      .closest(".lyra-input__item")
      ?.querySelector("input");
    assert(input != null);
    return input;
  };

  const typeTimeout = (value: string): void => {
    fireEvent.focus(field());
    fireEvent.change(field(), { target: { value } });
    fireEvent.blur(field());
  };

  it("should show and write a timeout in nanoseconds by default", async () => {
    const onTimeoutChange = vi.fn();
    await renderWithConsole(
      <MultiEdit.StalenessSection
        timeout={Number(TimeSpan.seconds(3).valueOf())}
        onTimeoutChange={onTimeoutChange}
      />,
    );
    expect(field().value).toBe("3s");
    typeTimeout("7s");
    expect(onTimeoutChange).toHaveBeenLastCalledWith(
      Number(TimeSpan.seconds(7).valueOf()),
    );
  });

  it("should show the default timeout when no element has one", async () => {
    await renderWithConsole(<MultiEdit.StalenessSection onTimeoutChange={vi.fn()} />);
    expect(field().value).toBe("5s");
    expect(field().placeholder).not.toBe("Mixed");
  });

  it("should show Mixed when the timeouts differ", async () => {
    await renderWithConsole(
      <MultiEdit.StalenessSection
        timeout={Number(TimeSpan.seconds(3).valueOf())}
        mixed
        onTimeoutChange={vi.fn()}
      />,
    );
    expect(field().value).toBe("");
    expect(field().placeholder).toBe("Mixed");
  });
});

describe("Reach", () => {
  it("should tell how many of the elements a section edits", () => {
    const { container } = render(<MultiEdit.Reach count={2} total={5} />);
    expect(container.textContent).toBe("2 of 5");
  });

  it("should show nothing for a section that edits every element", () => {
    const { container } = render(<MultiEdit.Reach count={5} total={5} />);
    expect(container.textContent).toBe("");
  });
});
