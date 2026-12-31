// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/ErrorLine.css";

import pluralize from "pluralize";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { HelpText } from "@/input/HelpText";
import type { Status } from "@/status";
import { Text } from "@/text";

/** The status of one cell or field that an {@link ErrorLine} covers. */
export interface FieldStatus {
  /** The id of the text that shows the message, for the control's aria-describedby. */
  id: string;
  /** Names the cell or field, such as "Value 1". */
  name: string;
  variant: Status.Variant;
  message: string;
}

export interface ErrorLineProps {
  /** The statuses in the order of the rows. Only errors and warnings show. */
  statuses: FieldStatus[];
  className?: string;
}

/** @returns the count of the errors and of the warnings, such as "(2 more errors)". */
const countText = (others: FieldStatus[]): string => {
  const counts = (["error", "warning"] as const).flatMap((variant) => {
    const count = others.filter((s) => s.variant === variant).length;
    return count === 0 ? [] : [`${count} more ${pluralize(variant, count)}`];
  });
  return `(${counts.join(", ")})`;
};

/**
 * One line of text for a grid or a list whose rows have no room for help text. It names
 * the first cell or field with an error, gives its message, and counts the others.
 * Warnings come after errors. A screen reader announces each change, so mount the line
 * while there is no error too.
 */
export const ErrorLine = ({ statuses, className }: ErrorLineProps): ReactElement => {
  const shown = statuses.filter(({ message }) => message !== "");
  const [first, ...others] = [
    ...shown.filter(({ variant }) => variant === "error"),
    ...shown.filter(({ variant }) => variant === "warning"),
  ];
  return (
    <>
      <div
        className={CSS.cls(CSS.BE("input", "error-line"), className)}
        aria-live="polite"
        aria-atomic
      >
        {first != null && (
          <HelpText id={first.id} variant={first.variant}>
            {`${first.name}: ${first.message}`}
          </HelpText>
        )}
        {others.length > 0 && (
          <Text.Text level="small" color={9}>
            {countText(others)}
          </Text.Text>
        )}
      </div>
      {others.map(({ id, name, message }) => (
        <span key={id} id={id} hidden>
          {`${name}: ${message}`}
        </span>
      ))}
    </>
  );
};
