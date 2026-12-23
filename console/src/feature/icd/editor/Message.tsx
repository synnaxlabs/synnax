// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { ICD as PICD, Panel } from "@synnaxlabs/pluto";
import { array, deep, type payload } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useUses } from "@/feature/icd/editor/useUses";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";

export interface MessageProps {
  /** The form path of the message. */
  path: deep.Path<icd.Message>;
  /** Focuses the name and selects it, for a message the user just added. */
  autoFocus?: boolean;
}

const FOCUSED_NAME_INPUT_PROPS = { autoFocus: true, selectOnFocus: true } as const;

const FORMAT_NAMES: Record<payload.Format, string> = {
  binary: "Binary",
  text: "Text",
  json: "JSON",
};

const USED_DESCRIPTION =
  "A task that uses the message shows an error until someone changes it.";

const formatChangeDescription = (fields: number, used: boolean): string => {
  const sentences: string[] = [];
  if (fields === 1) sentences.push("This removes its field.");
  else if (fields > 1) sentences.push(`This removes its ${fields} fields.`);
  if (used) sentences.push(USED_DESCRIPTION);
  return sentences.join(" ");
};

/**
 * Edits a message: its format, its cycle and reply times, the messages that answer it,
 * its HTTP request when it has one, how frames match it, and its fields. A format
 * switch replaces the payload with an empty one of the new format. When the message has
 * fields or tasks use the ICD, the switch asks first.
 */
export const Message = ({ path, autoFocus = false }: MessageProps): ReactElement => {
  const payloadPath = path.payload;
  const binary = deep.variant(payloadPath, "format", "binary");
  const text = deep.variant(payloadPath, "format", "text");
  const json = deep.variant(payloadPath, "format", "json");
  const { get, set, mode } = Form.useContext();
  const format = Form.useFieldValue(payloadPath.format);
  const key = Form.useFieldValue(path.key);
  const sentOverHTTP = Form.useFieldValue(path.http, { optional: true }) != null;
  // An HTTP request waits for its response, so it takes no reply time. The field still
  // shows a reply time that a request holds, so the user can clear it.
  const replyTime = Form.useFieldValue(path.replyTime, { optional: true });
  const timesReplies = !sentOverHTTP || replyTime != null;
  const { key: icdKey } = Panel.useTabResource();
  const confirm = ICD.useConfirm();
  // Uses that did not load can hold tasks, so the switch asks then too.
  const used = useUses(icdKey)?.length !== 0;
  const handleFormatChange = async (next: payload.Format): Promise<void> => {
    const current = get<icd.Payload>(payloadPath, { optional: true })?.value;
    if (current == null || current.format === next) return;
    const { fields } = current;
    if (fields.length > 0 || used) {
      const name = get<string>(path.name).value;
      const shown = name.trim() === "" ? "this message" : name;
      const confirmed = await confirm({
        icd: { key: icdKey, name: get<string>(PICD.formPath.name).value },
        title: "ICD.Change format",
        message: `Change ${shown} to ${FORMAT_NAMES[next]}?`,
        description: formatChangeDescription(fields.length, used),
        confirm: { label: "Change format" },
      });
      if (confirmed !== true) return;
      // Another client can change the fields while the confirm is open. Ask again.
      const after = get<icd.Payload>(payloadPath, { optional: true })?.value.fields;
      const keys = (f: readonly { key: string }[] = []) => f.map(({ key }) => key);
      if (!array.equalAsSets(keys(after), keys(fields)))
        return await handleFormatChange(next);
    }
    set(payloadPath, ICD.createPayload(next));
  };
  return (
    <Form.Sections className={CSS.BE("icd-editor", "details")}>
      <Form.Section title="Message">
        <Flex.Box x>
          <Form.TextField
            path={path.name}
            label="Name"
            inputProps={autoFocus ? FOCUSED_NAME_INPUT_PROPS : undefined}
          />
          <Input.Item label="Format" padHelpText>
            <Select.Buttons<payload.Format>
              value={format}
              onChange={(next: payload.Format) => void handleFormatChange(next)}
              preview={mode === "preview"}
            >
              <Select.Item<payload.Format> itemKey="binary">Binary</Select.Item>
              <Select.Item<payload.Format> itemKey="text">Text</Select.Item>
              <Select.Item<payload.Format> itemKey="json">JSON</Select.Item>
            </Select.Buttons>
          </Input.Item>
        </Flex.Box>
        <Flex.Box x>
          <ICD.SpanField
            path={path.cycleTime}
            label="Cycle time"
            placeholder="None"
            toValue={(span) => span}
          />
          {timesReplies && (
            <ICD.SpanField
              path={path.replyTime}
              label="Reply time"
              placeholder="100 ms"
              toValue={(span) => span}
            />
          )}
        </Flex.Box>
        <ICD.RepliesField message={key} />
      </Form.Section>
      {sentOverHTTP && (
        <Form.Section title="HTTP request">
          <ICD.HTTPRequestFields message={key} />
        </Form.Section>
      )}
      {format === "binary" && (
        <>
          <Form.Section title="Frame">
            <Flex.Box x>
              <ICD.Identifier path={binary} />
              <ICD.FormattedField<number>
                path={binary.length}
                label="Length"
                placeholder="Variable"
                unit="bytes"
                optional
                format={String}
                parse={(text) =>
                  ICD.orError(
                    ICD.parseUnsigned(text),
                    "Length must be a whole number of bytes",
                  )
                }
              />
            </Flex.Box>
            <ICD.IdentifierFields path={binary} />
          </Form.Section>
          <Form.Section title="Fields">
            <ICD.Fields path={binary.fields} encoding="binary" />
            <ICD.FieldsStatus path={binary.fields} />
          </Form.Section>
        </>
      )}
      {format === "text" && (
        <>
          <Form.Section title="Frame">
            <Flex.Box x>
              <Form.TextField path={text.prefix} label="Prefix" />
              <Form.TextField path={text.delimiter} label="Delimiter" />
            </Flex.Box>
          </Form.Section>
          <Form.Section title="Delimited fields">
            <ICD.Fields path={text.fields} encoding="delimited" />
          </Form.Section>
          <Form.Section title="Tagged fields">
            <ICD.Fields path={text.fields} encoding="tagged" />
            <ICD.FieldsStatus path={text.fields} />
          </Form.Section>
        </>
      )}
      {format === "json" && (
        <>
          <Form.Section title="Documents">
            <ICD.Match path={json} />
          </Form.Section>
          <Form.Section title="Fields">
            <ICD.Fields path={json.fields} encoding="json" />
            <ICD.FieldsStatus path={json.fields} />
          </Form.Section>
        </>
      )}
    </Form.Sections>
  );
};
