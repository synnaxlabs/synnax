// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/icd"
	xhttp "github.com/synnaxlabs/x/http"
)

// requestOf returns the method and the path of the request that message wm of ic sends,
// with each path parameter put into the path as fillPath puts it. A parameter takes its
// bound value, or else its default. It returns false when ic has no such message with
// an HTTP request.
func requestOf(ic icd.ICD, wm icd.WriteMessage) (xhttp.Method, string, bool) {
	m, ok := ic.Message(wm.Message)
	if !ok || m.HTTP == nil {
		return "", "", false
	}
	values := make(map[icd.FieldKey]string, len(wm.Bindings))
	for _, b := range wm.Bindings {
		vb, ok := b.Variant.(icd.ValueWriteBinding)
		if !ok {
			continue
		}
		if sv, ok := vb.Value.Variant.(icd.StringWriteValue); ok {
			values[vb.Field] = sv.Value
		}
	}
	segments := make(map[string]string)
	for _, p := range m.HTTP.Parameters {
		if p.Location != icd.HTTPParameterLocationPath {
			continue
		}
		if value, ok := values[p.Key]; ok {
			segments[p.Name] = value
		} else if p.Default != nil {
			segments[p.Name] = *p.Default
		}
	}
	return m.HTTP.Method, fillPath(m.HTTP.Path, segments), true
}

// fillPath returns path with each {name} that names a value of segments replaced by
// that value as one path segment, as the Driver fills it. Any other {name} stays.
func fillPath(path string, segments map[string]string) string {
	var out strings.Builder
	for {
		open := strings.IndexByte(path, '{')
		if open < 0 {
			break
		}
		closing := strings.IndexByte(path[open+1:], '}')
		if closing < 0 {
			break
		}
		closing += open + 1
		out.WriteString(path[:open])
		if value, ok := segments[path[open+1:closing]]; ok {
			out.WriteString(encodeSegment(value))
		} else {
			out.WriteString(path[open : closing+1])
		}
		path = path[closing+1:]
	}
	out.WriteString(path)
	return out.String()
}

// segmentMarks are the bytes other than letters and digits that one path segment
// holds as they are.
const segmentMarks = "-._~!$&'()*+,;=:@"

// encodeSegment returns value as one segment of a URL path, as the Driver encodes it:
// each byte other than a letter, a digit, or one of segmentMarks becomes %XX.
func encodeSegment(value string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := range len(value) {
		c := value[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
			strings.IndexByte(segmentMarks, c) >= 0 {
			out.WriteByte(c)
			continue
		}
		out.WriteByte('%')
		out.WriteByte(hex[c>>4])
		out.WriteByte(hex[c&0x0F])
	}
	return out.String()
}
