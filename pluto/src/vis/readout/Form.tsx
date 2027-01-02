// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, vis } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Enumeration } from "@/enumeration";
import { type Kind, useKind } from "@/vis/readout/kind";
import { AveragingField, CHANNEL_QUERY, FormatSection } from "@/vis/readout/TelemForm";

const path = deep.path<vis.ReadoutConfig>();

/** @returns how the readout that the form edits shows its channel. */
export const useFormKind = (): Kind => {
  const channel = Form.useFieldValue(path.channel);
  const enumeration = Form.useFieldValue(path.enumeration, { optional: true });
  return useKind({ channel, enumeration: enumeration ?? undefined }).kind;
};

export interface SourceSectionsProps {
  /** The name that a new enumeration starts with. */
  draftName: string;
}

/**
 * SourceSections edits what a readout shows: its channel, its enumeration, and the
 * format of a number. The form holds the fields of a readout config.
 */
export const SourceSections = ({ draftName }: SourceSectionsProps): ReactElement => {
  const { value, onChange } = Form.useField(path.channel);
  const kind = useFormKind();
  // A text channel shows no names, but its enumeration can still be cleared.
  const named = Form.useFieldValue(path.enumeration, { optional: true }) != null;
  return (
    <>
      <Form.Section title="Source">
        <Input.Item label="Channel" padHelpText={false}>
          <Channel.SelectSingle
            allowNone
            value={value}
            query={CHANNEL_QUERY}
            onChange={(key: channel.Key | null) => onChange(key ?? 0)}
          />
        </Input.Item>
        {(named || kind !== "text") && (
          <Enumeration.Field path={path.enumeration} draftName={draftName} />
        )}
        {kind === "number" && <AveragingField />}
      </Form.Section>
      {kind === "number" && <FormatSection />}
    </>
  );
};
