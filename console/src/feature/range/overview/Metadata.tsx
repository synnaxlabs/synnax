// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Ranger } from "@synnaxlabs/pluto";
import { compare, link } from "@synnaxlabs/x";
import type { KeyboardEvent, ReactElement } from "react";

import { RemoveButton, SaveButton } from "@/feature/range/overview/buttons";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

interface RangeKeyProps {
  rangeKey: ranger.Key;
}

interface PairProps extends RangeKeyProps {
  pair: ranger.metadata.Pair;
  preview: boolean;
}

const Pair = ({ rangeKey, pair, preview }: PairProps): ReactElement => {
  const { update } = Ranger.useUpdateMetadata();
  const { update: remove } = Ranger.useDeleteMetadata();
  const isLink = link.is(pair.value);
  return (
    <RecordPage.Field
      name={<RecordPage.FieldName>{pair.key}</RecordPage.FieldName>}
      actions={
        <>
          {isLink && (
            <Button.Button
              href={pair.value}
              target="_blank"
              autoFormatHref
              variant="text"
              size="small"
              textColor={9}
              tooltip="Open link"
            >
              <Icon.LinkExternal />
            </Button.Button>
          )}
          <Button.Copy
            text={pair.value}
            variant="text"
            size="small"
            textColor={9}
            tooltip="Copy value"
          />
          {!preview && (
            <RemoveButton onClick={() => remove({ rangeKey, key: pair.key })} />
          )}
        </>
      }
    >
      <Input.Text
        variant="shadow"
        value={pair.value}
        placeholder="Value"
        onlyChangeOnBlur
        preview={preview}
        className={CSS.BE("record-page", "field-value")}
        textColor={isLink ? "var(--pluto-primary-z)" : undefined}
        onChange={(value) =>
          update({ rangeKey, range: rangeKey, key: pair.key, value })
        }
      />
    </RecordPage.Field>
  );
};

interface DraftProps extends RangeKeyProps {
  onClose: () => void;
}

const pairPath = Ranger.metadataFormPath;

/** A new pair. It closes once the pair saves, so a failed save keeps the text. */
const PairDraft = ({ rangeKey, onClose }: DraftProps): ReactElement => {
  const { form, save } = Ranger.useCreateMetadataForm({
    query: null,
    initialValues: { key: "", value: "", range: rangeKey },
    afterSave: onClose,
  });
  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape") onClose();
    if (e.key === "Enter") save();
  };
  return (
    <Form.Form<typeof Ranger.metadataFormSchema> {...form}>
      <RecordPage.Field
        draft
        name={
          <Form.TextField
            path={pairPath.key}
            showLabel={false}
            padHelpText={false}
            className={CSS.cls(
              CSS.BE("record-page", "field-name"),
              CSS.BE("record-page", "field-input"),
            )}
            inputProps={{
              autoFocus: true,
              variant: "shadow",
              placeholder: "Key",
              onKeyDown: handleKeyDown,
            }}
          />
        }
        actions={
          <>
            <SaveButton onClick={() => save()} />
            <RemoveButton onClick={onClose} />
          </>
        }
      >
        <Form.TextField
          path={pairPath.value}
          showLabel={false}
          padHelpText={false}
          className={CSS.BE("record-page", "field-value")}
          inputProps={{
            variant: "shadow",
            placeholder: "Value",
            onKeyDown: handleKeyDown,
          }}
        />
      </RecordPage.Field>
    </Form.Form>
  );
};

const byKey = compare.by((p: ranger.metadata.Pair) => p.key);

interface MetadataProps extends RangeKeyProps {
  pairs: ranger.metadata.Pair[];
  adding: boolean;
  onAddingChange: (adding: boolean) => void;
  /** Shows the pairs without the controls that change them. */
  preview: boolean;
}

export const Metadata = ({
  rangeKey,
  pairs,
  adding,
  onAddingChange,
  preview,
}: MetadataProps): ReactElement => (
  <RecordPage.Section
    title="Metadata"
    icon={<Icon.Details />}
    actions={
      preview ? undefined : (
        <RecordPage.AddButton
          tooltip="Add metadata"
          onClick={() => onAddingChange(true)}
        />
      )
    }
  >
    <RecordPage.Fields>
      {pairs.toSorted(byKey).map((pair) => (
        <Pair key={pair.key} rangeKey={rangeKey} pair={pair} preview={preview} />
      ))}
      {adding && (
        <PairDraft rangeKey={rangeKey} onClose={() => onAddingChange(false)} />
      )}
    </RecordPage.Fields>
  </RecordPage.Section>
);
