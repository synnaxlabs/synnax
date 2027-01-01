// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

// FIPSRefusedPolicy returns the security policy of s and true when FIPS mode refuses
// it. FIPS mode refuses the Basic256 and Basic128Rsa15 policies.
func FIPSRefusedPolicy(s Server) (SecurityPolicy, bool) {
	var policy SecurityPolicy
	switch v := s.Connection.Security.Variant.(type) {
	case SignSecurity:
		policy = v.Policy
	case SignAndEncryptSecurity:
		policy = v.Policy
	default:
		return "", false
	}
	return policy, policy == SecurityPolicyBasic256 ||
		policy == SecurityPolicyBasic128Rsa15
}
