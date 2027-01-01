// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, Channel, Telem } from "@synnaxlabs/pluto";
import { type ReactElement, useState } from "react";

import { ConfirmEdit } from "@/feature/channel/overview/ConfirmEdit";
import type { PartProps } from "@/feature/channel/overview/Header";
import { Unit } from "@/feature/channel/overview/Unit";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

const VALUE_CLASS = CSS.BE("record-page", "field-value");

/** @returns what the user must know about a change of the data type of the channel. */
const retypeNote = (virtual: boolean): string => {
  const running =
    "A running task writes the new type after its next deploy. A running automation reads and writes the old type until its next deploy.";
  const kept = virtual ? "" : "Stored samples keep their data type. ";
  return `${kept}${running}`;
};

const TYPE_TRIGGER_PROPS = { variant: "shadow", "aria-label": "Data type" } as const;

const DataType = ({ ch, canEdit }: PartProps): ReactElement => {
  const stored = ch.dataType.toString();
  const [picked, setPicked] = useState<string | null>(null);
  // A failed change keeps the pick, so the user can try again. A pick made while the
  // last one saves stays too.
  const { update, variant } = Channel.useEdit({
    afterSuccess: ({ data }) =>
      setPicked((prev) => (prev === data.dataType ? null : prev)),
  });
  const lock = ch.payload.calculated ? "The calculation sets the data type" : null;
  const invalidatePrograms = Arc.useInvalidateAffectedPrograms();
  const handlePick = (dataType: string): void => {
    // The programs can be others than when the user last picked this type.
    invalidatePrograms({ channel: { key: ch.key, dataType } });
    setPicked(dataType);
  };
  const next = picked === stored ? null : picked;
  return (
    <RecordPage.Field name={<RecordPage.FieldName>Data type</RecordPage.FieldName>}>
      <div className={VALUE_CLASS}>
        <Telem.SelectDataType
          value={next ?? stored}
          onChange={handlePick}
          disabled={!canEdit || lock != null}
          hideDataTypes={[]}
          triggerProps={TYPE_TRIGGER_PROPS}
        />
        {next == null && lock != null && (
          <Text.Text
            level="small"
            color={9}
            className={CSS.BE("channel-overview", "note")}
          >
            {lock}
          </Text.Text>
        )}
        {next != null && (
          <ConfirmEdit
            key={next}
            note={retypeNote(ch.payload.virtual)}
            title="These automations and calculations will not start again until you fix them:"
            query={{ channel: { key: ch.key, dataType: next } }}
            label="Change data type"
            saving={variant === "loading"}
            onConfirm={() => update({ key: ch.key, dataType: next })}
            onCancel={() => setPicked(null)}
          />
        )}
      </div>
    </RecordPage.Field>
  );
};

const Key = ({ ch }: Pick<PartProps, "ch">): ReactElement => (
  <RecordPage.Field
    name={<RecordPage.FieldName>Key</RecordPage.FieldName>}
    actions={
      <Button.Copy
        text={String(ch.key)}
        size="small"
        variant="text"
        textColor={9}
        tooltip="Copy key"
      >
        <Icon.Copy />
      </Button.Copy>
    }
  >
    <Text.Text
      overflow="fade"
      className={CSS.cls(VALUE_CLASS, CSS.BE("channel-overview", "plain"))}
    >
      {String(ch.key)}
    </Text.Text>
  </RecordPage.Field>
);

export const Details = ({ ch, canEdit }: PartProps): ReactElement => (
  <RecordPage.Section title="Details" icon={<Icon.Info />}>
    <RecordPage.Fields>
      <DataType ch={ch} canEdit={canEdit} />
      <Unit ch={ch} canEdit={canEdit} />
      <Key ch={ch} />
    </RecordPage.Fields>
  </RecordPage.Section>
);
