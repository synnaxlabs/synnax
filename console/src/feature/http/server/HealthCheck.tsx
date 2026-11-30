// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep, http as xhttp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { formPath } from "@/feature/http/server/queries";
import { Form as PlatformForm } from "@/platform/form";

const path = formPath.healthCheck;
const response = deep.present(path.response);
const expectedString = deep.variant(response, "expectedValueType", "string");
const expectedNumber = deep.variant(response, "expectedValueType", "number");
const expectedBoolean = deep.variant(response, "expectedValueType", "boolean");

/** The methods that the Driver sends without a request body. */
const BODILESS_METHODS: ReadonlySet<xhttp.Method> = new Set(["GET", "HEAD", "DELETE"]);

/** Whether a health check accepts any successful response or one value in it. */
type Accept = "any" | "expected";

const ZERO_RESPONSES: Record<http.server.ResponseType, http.server.Response> = {
  string: { pointer: "", expectedValueType: "string", expectedValue: "" },
  number: { pointer: "", expectedValueType: "number", expectedValue: 0 },
  boolean: { pointer: "", expectedValueType: "boolean", expectedValue: true },
  null: { pointer: "", expectedValueType: "null" },
};

/** The section of the HTTP connect form that edits the health check request. */
export const HealthCheckSection = (): ReactElement => {
  const ctx = Form.useContext();
  const method = Form.useFieldValue(path.method);
  const valueType = Form.useFieldValue(path.response, {
    optional: true,
  })?.expectedValueType;
  const handleValidate = (validated: boolean) =>
    ctx.set(
      deep.widen<http.server.Response | undefined>(path.response),
      validated ? ZERO_RESPONSES.string : undefined,
    );
  const handleMethodChange = (next: xhttp.Method) => {
    if (BODILESS_METHODS.has(next)) ctx.set(path.body, "");
    // A HEAD response has no body, so a check for a value in it never passes.
    if (next === "HEAD") handleValidate(false);
  };
  return (
    <Form.Section title="Health check">
      <MethodField path={path.method} onChange={handleMethodChange} />
      <Form.TextField
        path={path.path}
        label="Path"
        padHelpText={false}
        inputProps={PATH_INPUT_PROPS}
      />
      <PlatformForm.KeyValueEditor
        path={path.headers}
        resourceName="header"
        label="Headers"
        keyField="name"
        keyPlaceholder="Content-Type"
        valuePlaceholder="application/json"
      />
      <PlatformForm.KeyValueEditor
        path={path.queryParams}
        resourceName="parameter"
        label="Query parameters"
        keyField="parameter"
        keyPlaceholder="limit"
        valuePlaceholder="100"
      />
      {!BODILESS_METHODS.has(method) && (
        <Form.TextField
          path={path.body}
          label="Body"
          padHelpText={false}
          inputProps={BODY_INPUT_PROPS}
        />
      )}
      {method !== "HEAD" && (
        <Input.Item label="Response" padHelpText={false}>
          <Select.Buttons<Accept>
            value={valueType == null ? "any" : "expected"}
            onChange={(accept: Accept) => handleValidate(accept === "expected")}
          >
            <Select.Item<Accept> itemKey="any">Any success</Select.Item>
            <Select.Item<Accept> itemKey="expected">Expected value</Select.Item>
          </Select.Buttons>
        </Input.Item>
      )}
      {method !== "HEAD" && valueType != null && (
        <>
          <Form.TextField
            path={response.pointer}
            label="JSON pointer"
            padHelpText={false}
            inputProps={POINTER_INPUT_PROPS}
          />
          <Form.Field
            path={response.expectedValueType}
            label="Value type"
            padHelpText={false}
          >
            {({ value }) => (
              <SelectValueType
                value={value}
                onChange={(type: http.server.ResponseType) =>
                  ctx.set(response, {
                    ...ZERO_RESPONSES[type],
                    pointer: ctx.get(response.pointer).value,
                  })
                }
              />
            )}
          </Form.Field>
          {valueType === "string" && (
            <Form.TextField
              path={expectedString.expectedValue}
              label="Expected value"
              padHelpText={false}
              inputProps={EXPECTED_INPUT_PROPS}
            />
          )}
          {valueType === "number" && (
            <Form.NumericField
              path={expectedNumber.expectedValue}
              label="Expected value"
              padHelpText={false}
            />
          )}
          {valueType === "boolean" && (
            <Form.CheckboxField
              path={expectedBoolean.expectedValue}
              label="Expected value"
              padHelpText={false}
            />
          )}
        </>
      )}
    </Form.Section>
  );
};

const PATH_INPUT_PROPS = { placeholder: "/health" } as const;

const BODY_INPUT_PROPS = { placeholder: '{"check": "ping"}' } as const;

const POINTER_INPUT_PROPS = { placeholder: "/status" } as const;

const EXPECTED_INPUT_PROPS = { placeholder: "ok" } as const;

const MethodField = Form.buildSelectField<xhttp.Method>({
  fieldProps: { label: "Method", padHelpText: false },
  inputProps: {
    resourceName: "method",
    allowNone: false,
    children: xhttp.METHODS.map((m) => (
      <Select.Item<xhttp.Method> key={m} itemKey={m}>
        {m}
      </Select.Item>
    )),
  },
});

const SelectValueType = (props: Select.ButtonsProps<http.server.ResponseType>) => (
  <Select.Buttons<http.server.ResponseType> {...props}>
    <Select.Item<http.server.ResponseType> itemKey="string">String</Select.Item>
    <Select.Item<http.server.ResponseType> itemKey="number">Number</Select.Item>
    <Select.Item<http.server.ResponseType> itemKey="boolean">Boolean</Select.Item>
    <Select.Item<http.server.ResponseType> itemKey="null">Null</Select.Item>
  </Select.Buttons>
);
