// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 stubs the Ginkgo nodes that the analyzer checks.
package v2

func It(string, ...any) bool                        { return true }
func Specify(string, ...any) bool                   { return true }
func Describe(string, ...any) bool                  { return true }
func BeforeEach(...any) bool                        { return true }
func AfterEach(...any) bool                         { return true }
func JustBeforeEach(...any) bool                    { return true }
func JustAfterEach(...any) bool                     { return true }
func BeforeAll(...any) bool                         { return true }
func AfterAll(...any) bool                          { return true }
func SynchronizedBeforeSuite(any, any, ...any) bool { return true }
func DeferCleanup(any, ...any)                      {}
func DescribeTable(string, ...any) bool             { return true }
func Entry(any, ...any) any                         { return nil }
func By(string, ...func())                          {}
