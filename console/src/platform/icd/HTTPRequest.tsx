// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { deep, http, uuid } from "@synnaxlabs/x";
import type { ReactElement } from "react";

const LOCATION_NAMES: Record<icd.HTTPParameterLocation, string> = {
  header: "Header",
  query: "Query",
  path: "Path",
};

const COLUMN_FIELDS = ["name", "location", "default"] as const;

const PATH_INPUT_PROPS = { placeholder: "None" } as const;

const renderCheckbox = Component.renderProp(Input.Checkbox);

/** @returns the row of a parameter in the table: its name, location, and default. */
const rowOf = ({ name, location, default: fallback }: icd.HTTPParameter) => [
  name,
  location,
  fallback ?? "",
];

/** @returns parameter with the values of row. An empty default is none. */
const fromRow = (
  parameter: icd.HTTPParameter,
  [name, location, fallback]: Input.TableCell[],
): icd.HTTPParameter => {
  const next: icd.HTTPParameter = {
    key: parameter.key,
    name: String(name),
    location: icd.httpParameterLocationZ.catch(parameter.location).parse(location),
  };
  return fallback === "" ? next : { ...next, default: String(fallback) };
};

const createRow = (): Input.TableCell[] => ["", "header", ""];

export interface HTTPRequestFieldsProps {
  /** The key of the message in its ICD, which the enclosing form edits. */
  message: icd.MessageKey;
}

/**
 * Edits the HTTP request of a message: its method, its path, whether a task may send
 * it again, and its headers, query parameters, and path parameters. A parameter with a
 * default sends it when a task gives no value. A name between braces in the path takes
 * the value of the path parameter with that name. Renders nothing for a message with
 * no HTTP request.
 */
export const HTTPRequestFields = ({
  message,
}: HTTPRequestFieldsProps): ReactElement | null => {
  const { set, mode } = PForm.useContext();
  const path = deep.present(PICD.formPath.messages[message].http);
  const request = PForm.useFieldValue(PICD.formPath.messages[message].http, {
    optional: true,
  });
  const statuses = PForm.useStatuses(path.parameters);
  if (request == null) return null;
  const { parameters } = request;
  const handleChange = (rows: Input.TableCell[][]) =>
    set(
      path.parameters,
      rows.map((row, i) =>
        fromRow(
          parameters.at(i) ??
            icd.httpParameterZ.parse({ key: uuid.create(), name: "" }),
          row,
        ),
      ),
    );
  const handleRemove = (index: number) =>
    set(
      path.parameters,
      parameters.filter((_, i) => i !== index),
    );
  const cellStatus = ({ x, y }: { x: number; y: number }) => {
    const parameter = parameters.at(y);
    if (parameter == null) return undefined;
    const at = `${String(path.parameters)}.${parameter.key}.${COLUMN_FIELDS[x]}`;
    return statuses.find(({ key }) => key != null && deep.pathsMatch(key, at));
  };
  return (
    <>
      <Flex.Box x>
        <PForm.Field<http.Method> path={path.method} label="Method">
          {({ value, onChange }) => (
            <Select.Simple<http.Method>
              resourceName="method"
              value={value}
              onChange={onChange}
              preview={mode === "preview"}
            >
              {http.METHODS.map((method) => (
                <Select.Item<http.Method> key={method} itemKey={method}>
                  {method}
                </Select.Item>
              ))}
            </Select.Simple>
          )}
        </PForm.Field>
        <PForm.TextField path={path.path} label="Path" inputProps={PATH_INPUT_PROPS} />
        <PForm.Field<boolean> path={path.idempotent} label="Idempotent">
          {renderCheckbox}
        </PForm.Field>
      </Flex.Box>
      <Input.Item label="Parameters" padHelpText={false}>
        <Input.Table
          value={parameters.map(rowOf)}
          onChange={handleChange}
          onRemove={handleRemove}
          createRow={createRow}
          rowKey={(i) => parameters[i]?.key ?? String(i)}
          resourceName="parameter"
          cellStatus={cellStatus}
          preview={mode === "preview"}
        >
          <Input.TableColumn name="Name" type="string" />
          <Input.TableColumn name="Location" type="string">
            {({ value, onChange, preview, variant, "aria-label": ariaLabel }) => (
              <Select.Simple<string>
                resourceName="location"
                value={value}
                onChange={onChange}
                preview={preview}
                variant="floating"
                triggerProps={{ variant, "aria-label": ariaLabel }}
              >
                {icd.HTTP_PARAMETER_LOCATIONS.map((location) => (
                  <Select.Item key={location} itemKey={location}>
                    {LOCATION_NAMES[location]}
                  </Select.Item>
                ))}
              </Select.Simple>
            )}
          </Input.TableColumn>
          <Input.TableColumn name="Default" type="string">
            {(props) => <Input.Text {...props} placeholder="None" />}
          </Input.TableColumn>
        </Input.Table>
      </Input.Item>
    </>
  );
};
