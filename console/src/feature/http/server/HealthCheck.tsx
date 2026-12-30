// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/server/HealthCheck.css";

import type { http } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep, http as xhttp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { formPath, INITIAL_VALUES } from "@/feature/http/server/queries";
import { CSS } from "@/platform/css";
import { Form as PlatformForm } from "@/platform/form";

const path = formPath.healthCheck;
const response = deep.present(path.response);
const OPTIONAL_RESPONSE = deep.widen<http.server.Response | undefined>(path.response);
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

/** The method and the path of the request, on one line. */
const RequestField = (): ReactElement => {
  const { set } = Form.useContext();
  const handleMethodChange = (method: xhttp.Method) => {
    if (BODILESS_METHODS.has(method)) set(path.body, "");
    // A HEAD response has no body, so a check for a value in it never passes.
    if (method === "HEAD") set(OPTIONAL_RESPONSE, undefined);
  };
  return (
    <Form.Field<string> path={path.path} label="Request" padHelpText={false}>
      {(p) => (
        <div className={CSS.B("health-check-request")}>
          <MethodField
            path={path.method}
            onChange={handleMethodChange}
            showLabel={false}
          />
          <Input.Text {...p} placeholder="Base path" />
        </div>
      )}
    </Form.Field>
  );
};

const RequestFields = (): ReactElement => {
  const { get, set } = Form.useContext();
  const method = Form.useFieldValue(path.method);
  const valueType = Form.useFieldValue(path.response, {
    optional: true,
  })?.expectedValueType;
  const handleAcceptChange = (accept: Accept) =>
    set(OPTIONAL_RESPONSE, accept === "expected" ? ZERO_RESPONSES.string : undefined);
  const handleTypeChange = (type: http.server.ResponseType) =>
    set(response, {
      ...ZERO_RESPONSES[type],
      pointer: get(response.pointer).value,
    });
  return (
    <>
      <RequestField />
      <PlatformForm.KeyValueEditor
        path={path.headers}
        resourceName="header"
        label="Headers"
        keyField="name"
      />
      <PlatformForm.KeyValueEditor
        path={path.queryParams}
        resourceName="parameter"
        label="Query parameters"
        keyField="parameter"
      />
      {!BODILESS_METHODS.has(method) && (
        <Form.TextField
          path={path.body}
          label="Body"
          padHelpText={false}
          inputProps={NONE_INPUT_PROPS}
        />
      )}
      {method !== "HEAD" && (
        <Input.Item label="Reply" padHelpText={false}>
          <Select.Buttons<Accept>
            value={valueType == null ? "any" : "expected"}
            onChange={handleAcceptChange}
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
              <SelectValueType value={value} onChange={handleTypeChange} />
            )}
          </Form.Field>
          {valueType === "string" && (
            <Form.TextField
              path={expectedString.expectedValue}
              label="Expected value"
              padHelpText={false}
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
    </>
  );
};

type Check = "default" | "custom";

/**
 * The request that tells whether the server is up. The Driver sends it when a person
 * connects, and needs a success reply.
 */
export const HealthCheckFields = (): ReactElement => {
  const { set } = Form.useContext();
  const value = Form.useFieldValue(path);
  // A custom check that still equals the default keeps its fields shown.
  const [custom, setCustom] = useState(false);
  const [draft, setDraft] = useState(value);
  const shown = custom || !deep.equal(value, INITIAL_VALUES.healthCheck);
  const handleChange = (next: Check) => {
    setCustom(next === "custom");
    if (next === "default") setDraft(value);
    set(path, next === "custom" ? draft : INITIAL_VALUES.healthCheck);
  };
  return (
    <>
      <Input.Item label="Health check" padHelpText={false}>
        <Select.Buttons<Check>
          value={shown ? "custom" : "default"}
          onChange={handleChange}
        >
          <Select.Item<Check> itemKey="default">GET base path</Select.Item>
          <Select.Item<Check> itemKey="custom">Custom</Select.Item>
        </Select.Buttons>
      </Input.Item>
      {shown && <RequestFields />}
    </>
  );
};

const NONE_INPUT_PROPS = { placeholder: "None" } as const;

const POINTER_INPUT_PROPS = { placeholder: "Whole body" } as const;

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
