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
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import type { Status } from "@synnaxlabs/lyra/status";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { deep, type http, uuid, type xy } from "@synnaxlabs/x";
import type { ReactElement, ReactNode, RefObject } from "react";

import {
  bodyText,
  type Edit,
  httpOf,
  type Line,
  type Parameter,
  parametersOf,
  parseBody,
  removeParameter,
  renames,
  sendsBody,
  setRows,
  typeValue,
} from "@/feature/http/task/request";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

/** Methods whose requests are not idempotent unless the request says so. */
const NON_IDEMPOTENT_METHODS: ReadonlySet<http.Method> = new Set(["POST", "PATCH"]);

const PATH_INPUT_PROPS = { placeholder: "None" } as const;

/**
 * @returns what the request sends for a header or a query parameter that shows no
 * value: an empty value that the endpoint binds, else the default, else nothing.
 */
const placeholderOf = (parameter: Parameter | undefined): string | undefined => {
  if (parameter == null) return undefined;
  if (parameter.value != null) return "Empty";
  return parameter.default ?? "Not sent";
};

/**
 * @returns the status of a path parameter with no value and no default, which the
 * request cannot send. A header or a query parameter with neither is not sent.
 */
const missingStatus = ({ name, value, default: fallback }: Parameter) =>
  value == null && fallback == null
    ? ({ variant: "error", message: ICD.needsValue(name) } as const)
    : undefined;

interface BodyFieldProps {
  payload: icd.Payload;
  onChange: (payload: icd.Payload) => void;
  preview: boolean;
}

/** The bytes that a request sends, which a user types. */
const BodyField = ({ payload, onChange, preview }: BodyFieldProps): ReactElement => (
  <ICD.FormattedInput<icd.Payload>
    label="Body"
    value={payload}
    onChange={(next) => {
      if (next != null) onChange(next);
    }}
    format={(p) => bodyText(p) ?? ""}
    parse={(text) => parseBody(payload, text)}
    placeholder="None"
    area
    className={CSS.B("request-body")}
    preview={preview}
  />
);

interface ParametersTableProps {
  label: string;
  /** Names one row in the add and remove buttons. */
  resourceName: string;
  /** The name of the column of the names. */
  keyName: string;
  parameters: Parameter[];
  onChange: (rows: { name: string; value: string }[]) => void;
  onRemove: (key: icd.FieldKey) => void;
  /** @returns the status of the name or the value of a parameter. */
  statusOf: (
    parameter: Parameter,
    column: "name" | "value",
  ) => Status.Crude | undefined;
  preview: boolean;
}

/**
 * The headers or the query parameters of a request, each with its value. The value of
 * a parameter with a default shows the default while the endpoint gives none, and a
 * parameter with neither is not sent.
 */
const ParametersTable = ({
  label,
  resourceName,
  keyName,
  parameters,
  onChange,
  onRemove,
  statusOf,
  preview,
}: ParametersTableProps): ReactElement => (
  <Input.Item label={label} padHelpText={false}>
    <Input.Table
      value={parameters.map(({ name, value }) => [name, value ?? ""])}
      onChange={(rows) =>
        onChange(
          rows.map(([name, value]) => ({ name: String(name), value: String(value) })),
        )
      }
      onRemove={(i) => onRemove(parameters[i].key)}
      rowKey={(i) => parameters[i]?.key ?? String(i)}
      resourceName={resourceName}
      cellStatus={({ x, y }: xy.XY) => {
        const parameter = parameters.at(y);
        return parameter == null
          ? undefined
          : statusOf(parameter, x === 0 ? "name" : "value");
      }}
      preview={preview}
    >
      <Input.TableColumn name={keyName} type="string">
        {(p) => <Input.Text {...p} placeholder="Key" />}
      </Input.TableColumn>
      <Input.TableColumn<string> name="Value" type="custom" empty="" parse={(t) => t}>
        {({ row, ...p }) => (
          <Input.Text {...p} placeholder={placeholderOf(parameters.at(row))} />
        )}
      </Input.TableColumn>
    </Input.Table>
  </Input.Item>
);

export interface RequestFieldsProps {
  /** The ICD of the endpoint, which an enclosing ICD.WithFormats opens. */
  icdKey: icd.Key;
  /** The write of the request message in the task form. */
  path: deep.Path<icd.WriteMessage>;
  /** The methods that the request can take. */
  methods: readonly http.Method[];
  /** Shows the body of a request whose method sends one. */
  body?: boolean;
  /** Shows whether the server takes a request sent twice as one. */
  idempotent?: boolean;
  /**
   * Called before an edit that changes where the request goes: its method, its path,
   * or the value of a path parameter.
   */
  onAddressChange?: () => void;
  /**
   * @returns whether another endpoint of the task sends the request. An edit of the
   * request then gives this endpoint a copy of it first, so the edit never changes what
   * another endpoint sends.
   */
  shared?: () => boolean;
  /** The key of each message that the task made. A copy of the request joins it. */
  made?: RefObject<Set<string>>;
  /** Fields after the path and the body. */
  children?: ReactNode;
}

/**
 * The request of an endpoint: the method, path, headers, query parameters, and path
 * parameters of its message, and the value that the endpoint gives each parameter. The
 * method, the path, and each name edit the message in its ICD, for each task that
 * sends it, and each value edits a binding of the write. A typed header or query
 * parameter is an open parameter of the message, with no default, and a binding of its
 * value. Another write of the message that gives it no value does not send it. A
 * message that follows its request by name, and each reply of it that does, takes the
 * new name of an edit. Renders nothing until the form of the ICD opens.
 */
export const RequestFields = ({
  icdKey,
  path,
  methods,
  body = false,
  idempotent = false,
  onAddressChange,
  shared,
  made,
  children,
}: RequestFieldsProps): ReactElement | null => {
  const ctx = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const format = ICD.useFormats().get(icdKey);
  const write = PForm.useFieldValue(path);
  const message = ICD.useMessage(icdKey, write.message);
  const icdStatuses = PForm.useStatuses(PICD.formPath.messages[write.message], {
    ctx: format,
  });
  const taskStatuses = PForm.useStatuses(path.bindings);
  if (format == null || message == null) return null;
  const request = httpOf(message);
  const messagePath = PICD.formPath.messages[message.key];
  const httpPath = deep.present(messagePath.http);
  const preview = isPreview || format.mode === "preview";
  /**
   * @returns the key of the message that an edit of the request changes: the request,
   * or a copy of it that this endpoint sends when shared says so.
   */
  const own = (): icd.MessageKey => {
    if (shared?.() !== true) return message.key;
    const copy: icd.Message = {
      ...message,
      key: uuid.create(),
      name: ICD.availableName(message.name, format.value().messages),
    };
    format.insert(PICD.formPath.messages, copy, message.key);
    made?.current.add(copy.key);
    ctx.set(path.message, copy.key);
    return copy.key;
  };
  /**
   * Edits the message that own gives. The edit is no batch: a batch sends at once,
   * and a plain edit waits until its value is valid, as a header with no name yet is
   * not.
   */
  const editMessage = (change: (at: typeof messagePath) => void) =>
    change(PICD.formPath.messages[own()]);
  const setHTTP = (next: icd.HTTPRequest) =>
    editMessage((at) => format.set(deep.present(at.http), next));
  const apply = ({ http: next, bindings }: Edit) => {
    // A value is a binding of this endpoint, so an edit of values alone copies nothing.
    if (!deep.equal(next, request)) setHTTP(next);
    ctx.set(path.bindings, bindings);
  };
  const edit = (): Edit => ({ http: request, bindings: write.bindings });
  const setLine = (next: Line) => {
    onAddressChange?.();
    format.batch(() => {
      const key = own();
      const messages = format.value().messages;
      const sent = messages.find((m) => m.key === key) ?? message;
      for (const [renamed, name] of renames(messages, sent, next))
        // A copy shares the replies of the request, so they keep their names.
        if (key === message.key || renamed === key)
          format.set(PICD.formPath.messages[renamed].name, name);
      const at = PICD.formPath.messages[key];
      format.set(deep.present(at.http), { ...request, ...next });
      const typed = bodyText(message.payload) != null;
      if (body && typed && !sendsBody(next.method) && sendsBody(request.method)) {
        const cleared = parseBody(message.payload, "");
        if ("value" in cleared) format.set(at.payload, cleared.value);
      }
    });
  };
  const statusAt = (statuses: Status.Crude[], at: string) =>
    statuses.find(({ key }) => key != null && deep.pathsMatch(key, at));
  const statusOf = (parameter: Parameter, column: "name" | "value") => {
    if (column === "name")
      return statusAt(
        icdStatuses,
        `${String(httpPath.parameters)}.${parameter.key}.name`,
      );
    const j = write.bindings.findIndex(({ field }) => field === parameter.key);
    return j < 0 ? undefined : statusAt(taskStatuses, String(path.bindings[j]));
  };
  const pathStatus = statusAt(icdStatuses, String(httpPath.path));
  const tableProps = (location: "header" | "query") => ({
    parameters: parametersOf(message, write.bindings, location),
    onChange: (rows: { name: string; value: string }[]) =>
      apply(setRows(edit(), location, rows)),
    onRemove: (key: icd.FieldKey) => apply(removeParameter(edit(), key)),
    statusOf,
    preview,
  });
  const pathParameters = parametersOf(message, write.bindings, "path");
  const typedBody = bodyText(message.payload) != null;
  // A method that the ICD editor set shows too, so the field never hides it.
  const shownMethods = methods.includes(request.method)
    ? methods
    : [...methods, request.method];
  return (
    <>
      <Input.Item label="Method" padHelpText={false}>
        <Select.Buttons<http.Method>
          value={request.method}
          onChange={(method: http.Method) => setLine({ ...request, method })}
          preview={preview}
        >
          {shownMethods.map((method) => (
            <Select.Item<http.Method> key={method} itemKey={method}>
              {method}
            </Select.Item>
          ))}
        </Select.Buttons>
      </Input.Item>
      {idempotent && NON_IDEMPOTENT_METHODS.has(request.method) && (
        <Input.Item label="Idempotent" padHelpText={false}>
          <Input.Checkbox
            value={request.idempotent}
            onChange={(next: boolean) => setHTTP({ ...request, idempotent: next })}
            preview={preview}
          />
        </Input.Item>
      )}
      <Input.Item
        label="Path"
        padHelpText={false}
        helpText={pathStatus?.message}
        status={pathStatus?.variant}
      >
        <Input.Text
          {...PATH_INPUT_PROPS}
          value={request.path}
          onChange={(next: string) => setLine({ ...request, path: next })}
          preview={preview}
        />
      </Input.Item>
      {body && sendsBody(request.method) && typedBody && (
        <BodyField
          payload={message.payload}
          onChange={(payload) => editMessage((at) => format.set(at.payload, payload))}
          preview={preview}
        />
      )}
      {body && sendsBody(request.method) && !typedBody && (
        <>
          <Input.Item label="Body" padHelpText={false}>
            <ICD.OpenInEditor icdKey={icdKey} message={message.key} />
          </Input.Item>
          <ICD.OpenValues path={path} message={message} />
        </>
      )}
      {children}
      {pathParameters.length > 0 && (
        <Flex.Box x wrap>
          {pathParameters.map((parameter) => {
            const status = statusOf(parameter, "value") ?? missingStatus(parameter);
            return (
              <Input.Item
                key={parameter.key}
                label={parameter.name}
                required={parameter.default == null}
                padHelpText={false}
                helpText={status?.message}
                status={status?.variant}
              >
                <Input.Text
                  value={parameter.value ?? ""}
                  onChange={(next: string) => {
                    onAddressChange?.();
                    const { value: bindings } = ctx.get(path.bindings);
                    ctx.set(path.bindings, typeValue(bindings, parameter, next));
                  }}
                  placeholder={parameter.default}
                  preview={preview}
                />
              </Input.Item>
            );
          })}
        </Flex.Box>
      )}
      <ParametersTable
        {...tableProps("query")}
        label="Query parameters"
        resourceName="parameter"
        keyName="Parameter"
      />
      <ParametersTable
        {...tableProps("header")}
        label="Headers"
        resourceName="header"
        keyName="Name"
      />
    </>
  );
};
