// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http as clientHTTP, icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import type { Status } from "@synnaxlabs/lyra/status";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { deep, type http, type xy } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useState } from "react";

import { Curl } from "@/feature/http/curl";
import {
  bodyText,
  type Edit,
  entriesOf,
  type Entry,
  fromCurl,
  httpOf,
  type Line,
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

const PATH_HELP = "Paste a cURL command to fill in the endpoint.";

/**
 * @returns what the request sends for a header or a query parameter that shows no
 * value: an empty value that the endpoint binds, else the default, else nothing.
 */
const placeholderOf = (entry: Entry | undefined): string | undefined => {
  if (entry == null) return undefined;
  if (entry.value != null) return "Empty";
  return entry.default ?? "Not sent";
};

/**
 * @returns the status of a path parameter with no value and no default, which the
 * request cannot send. A header or a query parameter with neither is not sent.
 */
const missingStatus = ({ name, value, default: fallback }: Entry) =>
  value == null && fallback == null
    ? ({ variant: "error", message: `${name} needs a value` } as const)
    : undefined;

interface PathFieldProps {
  server: clientHTTP.server.Server;
  value: string;
  onChange: (path: string) => void;
  /** Fills in the request from a cURL command that a user pastes. */
  onImport: Curl.Apply;
  status: Status.Crude | undefined;
  preview: boolean;
}

/** The path of a request, into which a user can paste a cURL command. */
const PathField = ({
  server,
  value,
  onChange,
  onImport,
  status,
  preview,
}: PathFieldProps): ReactElement => {
  const handlePaste = Curl.usePaste(server, onImport);
  return (
    <Input.Item
      label="Path"
      padHelpText={false}
      helpText={status?.message ?? (preview ? undefined : PATH_HELP)}
      status={status?.variant}
    >
      <Input.Text
        {...PATH_INPUT_PROPS}
        value={value}
        onChange={onChange}
        onPaste={handlePaste}
        preview={preview}
      />
    </Input.Item>
  );
};

interface BodyFieldProps {
  payload: icd.Payload;
  onChange: (payload: icd.Payload) => void;
  preview: boolean;
}

/**
 * The bytes that a request sends, which a user types. The text commits on blur. Text
 * that does not parse stays with its error until the next edit.
 */
const BodyField = ({ payload, onChange, preview }: BodyFieldProps): ReactElement => {
  const [refused, setRefused] = useState<{ text: string; error: string } | null>(null);
  const handleChange = (text: string) => {
    setRefused(null);
    const parsed = parseBody(payload, text);
    if ("error" in parsed) setRefused({ text, error: parsed.error });
    else onChange(parsed.value);
  };
  return (
    <Input.Item
      label="Body"
      padHelpText={false}
      showHelpText={false}
      helpText={refused?.error}
      status={refused == null ? undefined : "error"}
    >
      <Input.Text
        value={refused?.text ?? bodyText(payload) ?? ""}
        onChange={handleChange}
        placeholder="None"
        area
        className={CSS.B("request-body")}
        onlyChangeOnBlur
        preview={preview}
      />
    </Input.Item>
  );
};

interface ParametersTableProps {
  label: string;
  /** Names one row in the add and remove buttons. */
  resourceName: string;
  /** The name of the column of the names. */
  keyName: string;
  entries: Entry[];
  onChange: (rows: { name: string; value: string }[]) => void;
  onRemove: (key: icd.FieldKey) => void;
  /** @returns the status of the name or the value of an entry. */
  statusOf: (entry: Entry, column: "name" | "value") => Status.Crude | undefined;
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
  entries,
  onChange,
  onRemove,
  statusOf,
  preview,
}: ParametersTableProps): ReactElement => (
  <Input.Item label={label} padHelpText={false}>
    <Input.Table
      value={entries.map(({ name, value }) => [name, value ?? ""])}
      onChange={(rows) =>
        onChange(
          rows.map(([name, value]) => ({ name: String(name), value: String(value) })),
        )
      }
      onRemove={(i) => onRemove(entries[i].key)}
      rowKey={(i) => entries[i]?.key ?? String(i)}
      resourceName={resourceName}
      cellStatus={({ x, y }: xy.XY) => {
        const entry = entries.at(y);
        return entry == null ? undefined : statusOf(entry, x === 0 ? "name" : "value");
      }}
      preview={preview}
    >
      <Input.TableColumn name={keyName} type="string">
        {(p) => <Input.Text {...p} placeholder="Key" />}
      </Input.TableColumn>
      <Input.TableColumn<string> name="Value" type="custom" empty="" parse={(t) => t}>
        {({ row, ...p }) => (
          <Input.Text {...p} placeholder={placeholderOf(entries.at(row))} />
        )}
      </Input.TableColumn>
    </Input.Table>
  </Input.Item>
);

export interface RequestFieldsProps {
  /** The server that the endpoint sends to. */
  server: clientHTTP.server.Server;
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
  /** Fields after the path and the body. */
  children?: ReactNode;
}

/**
 * The request of an endpoint: the method, path, headers, query parameters, and path
 * parameters of its message, and the value that the endpoint gives each parameter. The
 * method, the path, and each name edit the message in its ICD, and each value edits a
 * binding of the write. A typed header or query parameter is an open parameter of the
 * message, with no default, and a binding of its value. Another write of the message
 * that gives it no value does not send it. A paste of a cURL command into the path fills
 * in the request. A message that follows its request by name,
 * and each reply of it that does, takes the new name of an edit. Renders nothing until
 * the form of the ICD opens.
 */
export const RequestFields = ({
  server,
  icdKey,
  path,
  methods,
  body = false,
  idempotent = false,
  onAddressChange,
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
  const typedBody = bodyText(message.payload) != null;
  const messagePath = PICD.formPath.messages[message.key];
  const httpPath = deep.present(messagePath.http);
  const preview = isPreview || format.mode === "preview";
  const apply = ({ http: next, bindings }: Edit) => {
    format.set(httpPath, next);
    ctx.set(path.bindings, bindings);
  };
  const edit = (): Edit => ({ http: request, bindings: write.bindings });
  const setRequest = (next: icd.HTTPRequest, payload?: icd.Payload) =>
    format.batch(() => {
      for (const [key, name] of renames(format.value().messages, message, next))
        format.set(PICD.formPath.messages[key].name, name);
      format.set(httpPath, next);
      if (payload != null) format.set(messagePath.payload, payload);
    });
  const setLine = (next: Line) => {
    onAddressChange?.();
    let payload: icd.Payload | undefined;
    if (body && typedBody && !sendsBody(next.method) && sendsBody(request.method)) {
      const cleared = parseBody(message.payload, "");
      if ("value" in cleared) payload = cleared.value;
    }
    setRequest({ ...request, ...next }, payload);
  };
  const handleImport: Curl.Apply = (command) => {
    const next = fromCurl(message, write.bindings, command, { methods, body });
    if (next.moved) onAddressChange?.();
    setRequest(next.http, next.payload);
    // A move gives each channel binding of the write a new channel, so this keeps them.
    const { value: held } = ctx.get(path.bindings);
    ctx.set(path.bindings, next.bind(held));
    return next.notes;
  };
  const statusAt = (statuses: Status.Crude[], at: string) =>
    statuses.find(({ key }) => key != null && deep.pathsMatch(key, at));
  const statusOf = (entry: Entry, column: "name" | "value") => {
    if (column === "name")
      return statusAt(icdStatuses, `${String(httpPath.parameters)}.${entry.key}.name`);
    const j = write.bindings.findIndex(({ field }) => field === entry.key);
    return j < 0 ? undefined : statusAt(taskStatuses, String(path.bindings[j]));
  };
  const pathStatus = statusAt(icdStatuses, String(httpPath.path));
  const tableProps = (location: "header" | "query") => ({
    entries: entriesOf(message, write.bindings, location),
    onChange: (rows: { name: string; value: string }[]) =>
      apply(setRows(edit(), location, rows)),
    onRemove: (key: icd.FieldKey) => apply(removeParameter(edit(), key)),
    statusOf,
    preview,
  });
  const pathEntries = entriesOf(message, write.bindings, "path");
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
            onChange={(next: boolean) =>
              format.set(httpPath, { ...request, idempotent: next })
            }
            preview={preview}
          />
        </Input.Item>
      )}
      <PathField
        server={server}
        value={request.path}
        onChange={(next) => setLine({ ...request, path: next })}
        onImport={handleImport}
        status={pathStatus}
        preview={preview}
      />
      {body && sendsBody(request.method) && typedBody && (
        <BodyField
          payload={message.payload}
          onChange={(payload) => format.set(messagePath.payload, payload)}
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
      {pathEntries.length > 0 && (
        <Flex.Box x wrap>
          {pathEntries.map((entry) => {
            const status = statusOf(entry, "value") ?? missingStatus(entry);
            return (
              <Input.Item
                key={entry.key}
                label={entry.name}
                required={entry.default == null}
                padHelpText={false}
                helpText={status?.message}
                status={status?.variant}
              >
                <Input.Text
                  value={entry.value ?? ""}
                  onChange={(next: string) => {
                    onAddressChange?.();
                    const { value: bindings } = ctx.get(path.bindings);
                    ctx.set(path.bindings, typeValue(bindings, entry, next));
                  }}
                  placeholder={entry.default}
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
