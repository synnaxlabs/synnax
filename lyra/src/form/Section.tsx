// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/form/Section.css";

import type {
  ComponentPropsWithoutRef,
  PropsWithChildren,
  ReactElement,
  ReactNode,
} from "react";

import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import { useCombinedRefs, useWheelScrollX } from "@/hooks";
import { Text } from "@/text";

export interface SectionsProps extends Flex.BoxProps {}

/**
 * Lays out sections. Stacked (the default), every label in every section shares one
 * column sized to the widest label and every control fills the rest. A `Flex.Box x` of
 * up to three fields is a row: it stays on one line, and its later fields line up with
 * the later fields of every other row. `--pluto-form-label-column` sets the label
 * column's track size, and `--pluto-form-row-label-gap` the space between the label of
 * a later field and its control. In a narrow container named `form`, a {@link Pair} and
 * {@link Halves} put each field on its own line. Side by side (`x`), each section is as
 * wide as its content: fields fill three rows, then continue in a further label and
 * control column pair. The side-by-side strip scrolls horizontally under a vertical
 * mouse wheel.
 */
export const Sections = ({
  className,
  direction,
  x,
  y,
  ref,
  ...rest
}: SectionsProps): ReactElement => {
  const dir = Flex.parseDirection(direction, x, y) ?? "y";
  const wheelRef = useWheelScrollX<HTMLDivElement>();
  const combinedRef = useCombinedRefs(ref, wheelRef);
  return (
    <Flex.Box
      className={CSS.cls(CSS.B("form-sections"), Dialog.STACK_CLASS, className)}
      direction={dir}
      ref={dir === "x" ? combinedRef : ref}
      empty
      {...rest}
    />
  );
};

export interface SectionProps extends Omit<Flex.BoxProps, "title"> {
  /** Omit it when the section's container already names it, such as a tab. */
  title?: string;
  /** Shown in the header, so they need a title. */
  actions?: ReactNode;
}

/** A group of fields inside `Sections`, under a header when it has a title. */
export const Section = ({
  title,
  actions,
  children,
  className,
  ...rest
}: SectionProps): ReactElement => (
  <Flex.Box className={CSS.cls(CSS.B("form-section"), className)} empty {...rest}>
    {title != null && (
      <Flex.Box
        x
        align="center"
        gap="small"
        className={CSS.BE("form-section", "header")}
      >
        <Text.Text level="h5" weight={500} color={11}>
          {title}
        </Text.Text>
        {actions}
      </Flex.Box>
    )}
    <div className={CSS.BE("form-section", "body")}>{children}</div>
  </Flex.Box>
);

export interface ColumnProps extends ComponentPropsWithoutRef<"div"> {}

/**
 * Stacks fields in a side-by-side section, so each column keeps the heights of its own
 * fields. A tall field, such as a table, then leaves no gaps in the columns beside it.
 * Stacked sections lay the fields out as if the column were absent.
 */
export const Column = ({ className, ...rest }: ColumnProps): ReactElement => (
  <div className={CSS.cls(CSS.BE("form-section", "column"), className)} {...rest} />
);

export interface AlignedProps extends Flex.BoxProps {}

/** Lines up its content with the controls of stacked sections, not their labels. */
export const Aligned = ({ className, ...rest }: AlignedProps): ReactElement => (
  <Flex.Box
    className={CSS.cls(CSS.BE("form-section", "aligned"), className)}
    y
    empty
    {...rest}
  />
);

export interface PairProps extends PropsWithChildren {}

/**
 * Up to two short fields on one line of stacked sections. The second starts at the
 * same place in every pair.
 */
export const Pair = ({ children }: PairProps): ReactElement => (
  <div className={CSS.BE("form-section", "pair")}>{children}</div>
);

export interface HalvesProps extends PropsWithChildren {}

/**
 * The control of a field in stacked sections, with room for a second field beside it.
 * Each control takes half the width, so a second field that comes or goes moves
 * nothing.
 */
export const Halves = ({ children }: HalvesProps): ReactElement => (
  <div className={CSS.BE("form-section", "halves")}>{children}</div>
);
