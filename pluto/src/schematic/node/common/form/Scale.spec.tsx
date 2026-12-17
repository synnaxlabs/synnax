// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form as Base } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useImperativeHandle } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Form } from "@/schematic/node/common/form";

const schema = z.object({ scale: z.number() });

const path = deep.path<z.infer<typeof schema>>();

interface FormHandle {
  get: () => number;
}

interface HostProps extends PropsWithChildren {
  initial: number;
  ref: React.Ref<FormHandle>;
}

// Mounts a Form with a single `scale` field and exposes the value the ScaleField writes
// back via a ref.
const Host = ({ initial, children, ref }: HostProps): ReactElement => {
  const methods = Base.use({ values: { scale: initial }, schema });
  useImperativeHandle(ref, () => ({ get: () => methods.get(path.scale).value }));
  return <Base.Form<typeof schema> {...methods}>{children}</Base.Form>;
};

const renderScale = (initial = 1) => {
  const ref: { current: FormHandle | null } = { current: null };
  const element = (
    <Host initial={initial} ref={ref}>
      <Form.ScaleField path={path.scale} />
    </Host>
  );
  const { container, rerender } = render(element);
  const findInput = (): HTMLInputElement =>
    container.querySelector('input[type="text"]') as HTMLInputElement;
  const commit = (value: string): number | undefined => {
    const input = findInput();
    fireEvent.change(input, { target: { value } });
    fireEvent.blur(input);
    return ref.current?.get();
  };
  return { container, findInput, commit, rerender: () => rerender(element) };
};

describe("Form.ScaleField", () => {
  describe("display value", () => {
    it.each([
      ["should display the underlying decimal scaled by 100", 0.5, "50"],
      ["should round the displayed value to the nearest integer", 1.234, "123"],
      ["should display 100 for a unit decimal value", 1, "100"],
      ["should display the lower bound when the underlying value is at it", 0.05, "5"],
    ])("%s", (_, initial, display) => {
      expect(renderScale(initial).findInput().value).toBe(display);
    });
  });

  describe("write-back", () => {
    it.each([
      ["should divide the percentage input by 100 when the user commits", "250", 2.5],
      // 5000 clamps to the 1000 percent maximum.
      [
        "should clamp values at or above the upper bound (1000) before writing",
        "5000",
        10,
      ],
      ["should clamp values below the lower bound (5) before writing", "1", 0.05],
      ["should round the underlying value to two decimal places", "247", 2.47],
    ])("%s", (_, input, value) => {
      expect(renderScale().commit(input)).toBe(value);
    });
  });

  describe("round-trip", () => {
    it("should preserve a 1.5 decimal value across display and re-commit", () => {
      const { findInput, commit, rerender } = renderScale(1.5);
      expect(findInput().value).toBe("150");
      expect(commit("150")).toBe(1.5);
      rerender();
      expect(findInput().value).toBe("150");
    });
  });

  describe("layout", () => {
    it("should render with the Scale label", () => {
      expect(renderScale().container.textContent).toContain("Scale");
    });

    it("should append a percent sign as the trailing content", () => {
      expect(renderScale().container.textContent).toContain("%");
    });
  });
});
