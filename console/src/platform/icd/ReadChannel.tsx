// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel } from "@synnaxlabs/pluto";
import { DataType, type deep, payload } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ChannelField } from "@/platform/icd/ChannelField";
import { converts, defaultDataType, takesScale } from "@/platform/icd/dataType";
import { type Field, hiddenDataTypes, type ReadSource } from "@/platform/icd/read";
import { Task } from "@/platform/task";

const STALE_CHANNEL_HELP =
  "This field no longer fits the data type of its channel. Deploy changes the data type.";

const OTHER_KIND_HELP =
  "This field no longer fits the data type of its channel. Pick another channel or Create channel.";

const STALE_DATA_TYPE_HELP =
  "This field no longer fits this data type. Deploy uses the default data type.";

const STALE_SCALE_HELP =
  "This field no longer holds numbers, so it cannot take a scale";

const VIRTUAL_HELP =
  "This is a virtual channel, so its values are not saved. Pick Create channel to save them.";

const SKIP_INVALID_PROPS = {
  tooltip: "Write nothing for a missing or invalid value, with no warning",
} as const;

/** @returns the scale that a task reads the field through, if the field takes one. */
const scaleOf = (
  field: Field,
  binding?: Pick<icd.ReadBinding, "scale">,
): icd.ReadBinding["scale"] => (takesScale(field) ? binding?.scale : undefined);

/**
 * @returns whether the read loses the values of the field: its channel is virtual, and
 * the read has a time field or saves another field.
 */
const useLosesValues = (
  read: icd.ReadMessage,
  fields: Field[],
  field: icd.FieldKey,
): boolean => {
  const keys = read.bindings.map((b) => b.channel).filter((key) => key !== 0);
  const { data } = Channel.useResultMultiple(
    keys.length === 0 ? null : { where: { key: { in: keys } } },
  );
  const isVirtual = (key: channel.Key): boolean | undefined =>
    data?.find((ch) => ch.key === key)?.virtual;
  const own = read.bindings.find((b) => b.field === field);
  if (own == null || isVirtual(own.channel) !== true) return false;
  if (read.time != null) return true;
  return read.bindings.some((b) => {
    if (b.channel !== 0) return isVirtual(b.channel) === false;
    const f = fields.find(({ key }) => key === b.field);
    return f != null && !new DataType(defaultDataType(f, scaleOf(f, b))).isVariable;
  });
};

export interface ReadChannelProps {
  path: deep.Path<ReadSource>;
  /** The index of the message in the source's reads. */
  read: number;
  /** The field, which the read binds. */
  field: Field;
  /** The fields of the message format. */
  fields: Field[];
}

/** The channel that a task reads a field of a message into, and its data type. */
export const ReadChannel = ({
  path,
  read,
  field,
  fields,
}: ReadChannelProps): ReactElement | null => {
  const { set } = Form.useContext();
  const isPreview = Task.useIsPreview();
  const readPath = path.messages[read];
  const value = Form.useFieldValue(readPath);
  const skipped = Form.useFieldValue(path.disabled);
  const losesValues = useLosesValues(value, fields, field.key);
  const i = value.bindings.findIndex((b) => b.field === field.key);
  if (i < 0) return null;
  const binding = value.bindings[i];
  const staleScale =
    !takesScale(field) && (binding.scale != null || binding.raw != null);
  const removeScale = () => {
    const { scale: _, raw: __, ...rest } = binding;
    set(readPath.bindings, value.bindings.with(i, rest));
  };
  const through = scaleOf(field, binding);
  const staleDataType =
    binding.channel === 0 &&
    binding.dataType != null &&
    binding.dataType !== "" &&
    !converts(field, binding.dataType, through);
  return (
    <>
      <ChannelField
        path={readPath.bindings[i].channel}
        namePath={readPath.bindings[i].name}
        rawPath={readPath.bindings[i].raw}
        skipped={skipped}
      />
      <Task.Payload.DataTypeField
        path={readPath.bindings[i].dataType}
        channel={binding.channel}
        defaultDataType={defaultDataType(field, through)}
        hideDataTypes={hiddenDataTypes(field, through)}
      />
      {value.time !== field.key && (
        <Form.CheckboxField
          label="Skip invalid values"
          path={readPath.bindings[i].invalidSkipped}
          inputProps={SKIP_INVALID_PROPS}
          padHelpText={false}
        />
      )}
      {losesValues && <Text.Text status="disabled">{VIRTUAL_HELP}</Text.Text>}
      {binding.channel !== 0 && (
        <StaleChannel channel={binding.channel} field={field} through={through} />
      )}
      {staleDataType && <Text.Text status="warning">{STALE_DATA_TYPE_HELP}</Text.Text>}
      {staleScale && (
        <Flex.Box x align="center" justify="between">
          <Text.Text status="error">{STALE_SCALE_HELP}</Text.Text>
          {!isPreview && (
            <Button.Button variant="text" size="small" onClick={removeScale}>
              Remove scale
            </Button.Button>
          )}
        </Flex.Box>
      )}
    </>
  );
};

interface StaleChannelProps {
  channel: channel.Key;
  field: Field;
  /** The scale that the task reads the field through, if any. */
  through?: icd.ReadBinding["scale"];
}

const isNumber = (dataType: string): boolean =>
  payload.isNumber(payload.kindOf(dataType));

/**
 * Says that the channel can no longer hold the values of the field. Deploy changes a
 * number type to another one, and refuses a channel of any other kind.
 */
const StaleChannel = ({
  channel: key,
  field,
  through,
}: StaleChannelProps): ReactElement | null => {
  const { data } = Channel.useResultDataType({ key });
  if (data == null || converts(field, data.toString(), through)) return null;
  return isNumber(data.toString()) && isNumber(defaultDataType(field, through)) ? (
    <Text.Text status="warning">{STALE_CHANNEL_HELP}</Text.Text>
  ) : (
    <Text.Text status="error">{OTHER_KIND_HELP}</Text.Text>
  );
};
