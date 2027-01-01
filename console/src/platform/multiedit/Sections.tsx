// Copyright 2027 Synnax Labs, Inc.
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
import { common } from "@/platform/multiedit/selection";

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

/** Reads and writes one field of the selected elements that declare it. */
interface Editable<F extends string, V> {
  values: (field: F) => Array<V | undefined>;
  set: (field: F, value: V) => void;
}

export interface TelemetrySectionsProps {
  selection: Editable<"stalenessTimeout", number> &
    Editable<"notation", notation.Notation> &
    Editable<"precision", number>;
  /** How many elements the selection holds. */
  total: number;
}

/**
 * Edits the staleness timeout and the number format of several elements. A section
 * shows only when an element declares its field. A field whose values differ shows
 * Mixed.
 */
export const TelemetrySections = ({
  selection,
  total,
}: TelemetrySectionsProps): ReactElement => {
  const timeouts = selection
    .values("stalenessTimeout")
    .map((t) => t ?? Staleness.DEFAULT_TIMEOUT);
  const timeout = common(timeouts);
  const notations = selection.values("notation").map((n) => n ?? "standard");
  const precisions = selection.values("precision").map((p) => p ?? 2);
  return (
    <>
      {timeouts.length > 0 && (
        <Form.Section
          title="Staleness"
          actions={<Reach count={timeouts.length} total={total} />}
        >
          <Input.Item label="Timeout" align="start" padHelpText={false}>
            <Input.TimeSpan
              inline
              value={timeout}
              placeholder={timeout == null ? "Mixed" : undefined}
              onChange={(v: number) => selection.set("stalenessTimeout", v)}
              check={Staleness.checkTimeout}
            />
          </Input.Item>
        </Form.Section>
      )}
      {precisions.length > 0 && (
        <Form.Section
          title="Number format"
          actions={<Reach count={precisions.length} total={total} />}
        >
          <Input.Item label="Notation" align="start" padHelpText={false}>
            <Notation.Select
              value={common(notations)}
              onChange={(v: notation.Notation) => selection.set("notation", v)}
            />
          </Input.Item>
          <Input.Item label="Precision" align="start" padHelpText={false}>
            <Input.Numeric
              value={common(precisions)}
              placeholder="Mixed"
              onChange={(v: number) => selection.set("precision", v)}
              integer
              bounds={notation.PRECISION_BOUNDS}
            />
          </Input.Item>
        </Form.Section>
      )}
    </>
  );
};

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
