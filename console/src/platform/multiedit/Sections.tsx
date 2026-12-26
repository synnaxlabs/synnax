// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/multiedit/Sections.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { Notation, Staleness } from "@synnaxlabs/pluto";
import { notation } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";

interface SectionProps {
  /** Shown in the header after the title, such as how many elements it edits. */
  actions?: ReactNode;
}

export interface ColorsSectionProps extends SectionProps, PropsWithChildren {}

/**
 * Holds the color controls of several elements. The label column keeps its width as
 * the Selection control appears and leaves.
 */
export const ColorsSection = ({
  children,
  actions,
}: ColorsSectionProps): ReactElement => (
  <Form.Section title="Colors" className={CSS.B("multiedit-colors")} actions={actions}>
    {children}
  </Form.Section>
);

export interface StalenessSectionProps extends SectionProps, PropsWithChildren {
  /** The timeout in nanoseconds. */
  timeout?: number;
  /** Whether the timeouts differ across the elements, so the field shows Mixed. */
  mixed?: boolean;
  onTimeoutChange: (value: number) => void;
}

/** Edits the staleness timeout of several elements, below the fields in children. */
export const StalenessSection = ({
  children,
  timeout,
  mixed = false,
  onTimeoutChange,
  actions,
}: StalenessSectionProps): ReactElement => (
  <Form.Section title="Staleness" actions={actions}>
    {children}
    <Input.Item label="Timeout" align="start" padHelpText={false}>
      <Input.TimeSpan
        inline
        value={mixed ? undefined : (timeout ?? Staleness.DEFAULT_TIMEOUT)}
        placeholder={mixed ? "Mixed" : undefined}
        onChange={onTimeoutChange}
        check={Staleness.checkTimeout}
      />
    </Input.Item>
  </Form.Section>
);

export interface NumberFormatSectionProps extends SectionProps {
  notation?: notation.Notation;
  precision?: number;
  /** The fields whose values differ across the elements, which show as Mixed. */
  mixed?: { notation?: boolean; precision?: boolean };
  onNotationChange: (value: notation.Notation) => void;
  onPrecisionChange: (value: number) => void;
}

/** Edits the notation and precision of several elements. */
export const NumberFormatSection = ({
  notation: selected = "standard",
  precision = 2,
  mixed,
  onNotationChange,
  onPrecisionChange,
  actions,
}: NumberFormatSectionProps): ReactElement => (
  <Form.Section title="Number format" actions={actions}>
    <Input.Item label="Notation" align="start" padHelpText={false}>
      <Notation.Select
        value={mixed?.notation === true ? undefined : selected}
        onChange={onNotationChange}
      />
    </Input.Item>
    <Input.Item label="Precision" align="start" padHelpText={false}>
      <Input.Numeric
        value={mixed?.precision === true ? undefined : precision}
        placeholder="Mixed"
        onChange={onPrecisionChange}
        integer
        bounds={notation.PRECISION_BOUNDS}
      />
    </Input.Item>
  </Form.Section>
);

export interface ReachProps {
  /** How many elements the section edits. */
  count: number;
  /** How many elements the selection holds. */
  total: number;
}

/** Tells how many of the selected elements a section edits, when not all of them. */
export const Reach = ({ count, total }: ReachProps): ReactElement | null =>
  count < total ? (
    <Text.Text level="small" color={9}>
      {count} of {total}
    </Text.Text>
  ) : null;
