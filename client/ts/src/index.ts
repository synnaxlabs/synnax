// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimestamp, Timestamp } from "@synnaxlabs/x";

import type { access } from "@/access";
import type { arc } from "@/arc";
import { channel } from "@/channel";
import { framer } from "@/framer";

export { access } from "@/access";
export { actions } from "@/actions";
export { arc } from "@/arc";
export { auth } from "@/auth";
export { batch } from "@/batch";
export { bus } from "@/bus";
export { can } from "@/can";
export { certificate } from "@/certificate";
export { channel } from "@/channel";
export {
  type ConnectOptions,
  type ConstructorParams,
  default as Synnax,
  type SynnaxParams,
  synnaxParamsZ,
} from "@/client";
export { color } from "@/color";
export * from "@/connection";
export { control } from "@/control";
export { device } from "@/device";
export { enumeration } from "@/enumeration";
export {
  AccessDeniedError,
  AccountLinkedError,
  APIKeyUnavailableError,
  AuthError,
  ContiguityError,
  ControlError,
  DisconnectedError,
  ExpiredLicenseError,
  ExpiredTokenError,
  InternalError,
  InvalidCredentialsError,
  InvalidLicenseError,
  InvalidTokenError,
  isConnectionError,
  LicenseError,
  LicenseFingerprintError,
  LicenseLimitError,
  MissingCredentialsError,
  MissingLicenseError,
  MultipleFoundError,
  NotCachedError,
  NotFoundError,
  PathError,
  PlanChangedError,
  ProviderLinkedError,
  QueryError,
  RouteError,
  SessionEndedError,
  UnauthorizedError,
  UnexpectedError,
  UnsupportedError,
  ValidationError,
} from "@/errors";
export { ethercat } from "@/ethercat";
export { framer } from "@/framer";
export { group } from "@/group";
export { http } from "@/http";
export { icd } from "@/icd";
export { imex } from "@/imex";
export { impact } from "@/impact";
export { kafka } from "@/kafka";
export { label } from "@/label";
export { labjack } from "@/labjack";
export { license } from "@/license";
export { lineplot } from "@/lineplot";
export { log } from "@/log";
export { modbus } from "@/modbus";
export { mqtt } from "@/mqtt";
export { ni } from "@/ni";
export { node } from "@/node";
export { opcua } from "@/opcua";
export { pagerduty } from "@/pagerduty";
export { panel } from "@/panel";
export { project } from "@/project";
export { query } from "@/query";
export { rack } from "@/rack";
export { ranger } from "@/ranger";
export { resource } from "@/resource";
export { schematic } from "@/schematic";
export { secret } from "@/secret";
export { serial } from "@/serial";
export { sift } from "@/sift";
export { status, type StatusZodObject } from "@/status";
export { table } from "@/table";
export { task } from "@/task";
export { tcp } from "@/tcp";
export { tls } from "@/tls";
export { udp } from "@/udp";
export { user } from "@/user";
export { view } from "@/view";
export {
  type CrudeDataType,
  type CrudeDensity,
  type CrudeRate,
  type CrudeSize,
  type CrudeTimeSpan,
  type CrudeTimestamp,
  DataType,
  Density,
  MultiSeries,
  Rate,
  Series,
  type TelemValue,
  TimeRange,
  TimeSpan,
  Timestamp,
  type TimestampFormat,
  type TimeZone,
  type TypedArray,
} from "@synnaxlabs/x";

/** @deprecated Use `Timestamp`. The next minor release removes it. */
export const TimeStamp = Timestamp;
/** @deprecated Use `Timestamp`. The next minor release removes it. */
export type TimeStamp = Timestamp;
/** @deprecated Use `CrudeTimestamp`. The next minor release removes it. */
export type CrudeTimeStamp = CrudeTimestamp;

export type Policy = access.policy.Policy;
export type Role = access.role.Role;
export type Param = arc.types.Param;
export const Channel = channel.Channel;
export type Channel = channel.Channel;
export const isCalculated = channel.isCalculated;
export const Frame = framer.Frame;
export type Frame = framer.Frame;
