// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/Checkbox.css";

import { type ReactElement, useLayoutEffect, useRef } from "react";

import { CSS } from "@/css";
import { useCombinedRefs } from "@/hooks";
import { Boolean, type BooleanProps } from "@/input/Boolean";

/** Props for {@link Checkbox}. */
export interface CheckboxProps extends Omit<BooleanProps, "inputType"> {
  /**
   * Draws a dash in place of the check, for a choice that is partly made, such as a
   * folder with some of its items picked.
   */
  indeterminate?: boolean;
}

/** A boolean input drawn as a checkbox. Use it for a choice the user then submits. */
export const Checkbox = ({
  indeterminate = false,
  className,
  ref,
  ...rest
}: CheckboxProps): ReactElement => {
  const inputRef = useRef<HTMLInputElement>(null);
  // A screen reader reads the mixed state only from this property, which has no
  // attribute. It runs on each render, as a preview swaps in a new input.
  useLayoutEffect(() => {
    if (inputRef.current != null) inputRef.current.indeterminate = indeterminate;
  });
  const combinedRef = useCombinedRefs(ref, inputRef);
  return (
    <Boolean
      {...rest}
      ref={combinedRef}
      inputType="checkbox"
      className={CSS.cls(indeterminate && CSS.M("indeterminate"), className)}
    />
  );
};
