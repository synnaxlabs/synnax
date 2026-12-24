// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep, notation } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { Channel } from "@/channel";
import { Notation } from "@/notation";
import { Staleness } from "@/vis/staleness";

type ValueTelemFormT = Pick<
  schematic.NumericTelemConfig,
  "channel" | "rollingAverage" | "precision" | "notation"
> & { units: string };

const path = deep.path<ValueTelemFormT>();

/** AveragingField edits how many samples a value averages. */
export const AveragingField = (): ReactElement => {
  const { value, onChange } = Form.useField(path.rollingAverage);
  return (
    <Input.Item label="Averaging window" padHelpText={false}>
      <Input.Numeric
        value={value}
        bounds={{ lower: 1, upper: 100 }}
        integer
        onChange={onChange}
      />
    </Input.Item>
  );
};

/** FormatSection edits how a value writes its number. */
export const FormatSection = (): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <Form.Section title="Format">
      <Input.Item label="Notation" padHelpText={false}>
        <Notation.Select
          value={value.notation}
          onChange={(notation: notation.Notation) => onChange({ ...value, notation })}
        />
      </Input.Item>
      <Input.Item label="Precision" padHelpText={false}>
        <Input.Numeric
          value={value.precision ?? 2}
          onChange={(precision) => onChange({ ...value, precision })}
          integer
          bounds={notation.PRECISION_BOUNDS}
        />
      </Input.Item>
      <Form.TextField
        path={path.units}
        label="Units"
        align="start"
        padHelpText={false}
      />
    </Form.Section>
  );
};

/** Finds the channels that a value can show. */
export const CHANNEL_QUERY: Channel.ListQuery = {
  where: { not: { dataType: { eq: DataType.VIDEO } } },
};

/** Finds the channels that a sparkline can draw. */
export const SPARKLINE_CHANNEL_QUERY: Channel.ListQuery = {
  where: { not: { dataType: { in: DataType.ALL.filter((t) => !t.isNumeric) } } },
};

/**
 * TelemForm renders telemetry sections; place it inside `Form.Sections`. The children
 * are sections that go after the source.
 */
export const TelemForm = ({ children }: PropsWithChildren): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <>
      <Form.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            value={value.channel}
            query={CHANNEL_QUERY}
            onChange={(key: channel.Key | null) =>
              onChange({ ...value, channel: key ?? 0 })
            }
            allowNone
          />
        </Input.Item>
        <AveragingField />
      </Form.Section>
      {children}
      <FormatSection />
      <Form.Section title="Staleness">
        <Staleness.TimeoutField />
      </Form.Section>
    </>
  );
};
