// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Text } from "@synnaxlabs/lyra/text";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { valueKind } from "@/platform/icd/dataType";
import { writeFields } from "@/platform/icd/read";
import { WordValue } from "@/platform/icd/States";
import { ValueField } from "@/platform/icd/ValueField";
import { hasWords } from "@/platform/icd/words";
import { initialValue } from "@/platform/icd/write/write";
import { Task } from "@/platform/task";

/** @returns the text that says a field with no default needs a value to send. */
export const needsValue = (name: string): string =>
  `${name} has no default, so it needs a value.`;

export interface OpenValuesProps {
  /** The write of the request in the task form. */
  path: deep.Path<icd.WriteMessage>;
  message: icd.Message;
}

/**
 * The fixed value of each field that a request sends with one, and an error for each
 * field that it sends with no default and no value.
 */
export const OpenValues = ({ path, message }: OpenValuesProps): ReactElement | null => {
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const bindings = PForm.useFieldValue(path.bindings);
  const fields = writeFields(message);
  const valued = bindings.flatMap((b, i) => {
    const field = fields.find(({ key }) => key === b.field);
    return b.type === "value" && field != null ? [{ field, i }] : [];
  });
  const missing = fields.filter(
    ({ key, default: fallback }) =>
      fallback == null && !bindings.some(({ field }) => field === key),
  );
  if (valued.length === 0 && missing.length === 0) return null;
  return (
    <PForm.Aligned>
      <Flex.Box x wrap>
        {valued.map(({ field, i }) => {
          const valuePath = deep.variant(path.bindings[i], "type", "value").value;
          const json = "pointer" in field ? field : null;
          return json != null && hasWords(json) ? (
            <WordValue
              key={field.key}
              path={deep.variant(valuePath, "type", json.type).value}
              field={json}
              label={field.name}
            />
          ) : (
            <ValueField
              key={field.key}
              type={valueKind(field)}
              path={valuePath.value}
              label={field.name}
            />
          );
        })}
        {missing.map((field) => (
          <Flex.Box key={field.key} x align="center">
            <Text.Text status="error">{needsValue(field.name)}</Text.Text>
            {!isPreview && (
              <Button.Button
                variant="text"
                size="small"
                onClick={() =>
                  set(path.bindings, [
                    ...bindings,
                    { type: "value", field: field.key, value: initialValue(field) },
                  ])
                }
              >
                Give {field.name} a value
              </Button.Button>
            )}
          </Flex.Box>
        ))}
      </Flex.Box>
    </PForm.Aligned>
  );
};
