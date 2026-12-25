// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// csvFlushSize is the number of bytes the encoder accumulates before writing them out.
const csvFlushSize = 64 << 10

// NewCSVEncoder returns an encoder that writes a read as CSV. The header names a time
// column, then each data channel. A channel named "time" takes its name and key, such
// as "time (1048577)". Each row holds one stamp of the samples of the read, in time
// order, and the sample of each channel at that stamp. The cell of a channel with no
// sample there is empty. An empty variable-length
// sample is written as "", so it differs from a missing one. A channel name, string,
// JSON, or bytes cell that starts with =, +, -, @, a tab, or a carriage return, and is
// not only a decimal number, gets a leading ' and quotes, so a spreadsheet does not run
// it as a formula. A cell that starts with ' gets one more ' when formula text follows
// its ' characters. A latest or earliest read holds only the newest or oldest rows. A
// read of a channel with no time or of a video channel, or a read under a limit
// reduction, fails before the first byte. A read that fails after the first byte
// truncates the body.
func NewCSVEncoder() http.Encoder { return csvEncoder{} }

type csvEncoder struct{}

// ContentType implements http.Encoder.
func (csvEncoder) ContentType() string { return "text/csv" }

// EncodeStream implements http.Encoder. value must be a ReadResponse. ctx bounds the
// iterators that the encoder opens.
func (csvEncoder) EncodeStream(ctx context.Context, w io.Writer, value any) error {
	res, err := readResponse(value)
	if err != nil {
		return err
	}
	read, err := newColumns(ctx, res)
	if err != nil {
		return err
	}
	columns := make([]*column, len(read))
	for i := range read {
		columns[i] = &read[i]
	}
	if err = openColumns(ctx, res, columns); err != nil {
		return err
	}
	buf := append(make([]byte, 0, csvFlushSize), timeColumn...)
	for i, c := range columns {
		name := c.name
		if name == timeColumn {
			name = keyedName(res.Channels[i])
		}
		buf = append(buf, ',')
		buf = appendCSVText(buf, []byte(name))
	}
	buf = append(buf, '\n')
	buf, err = writeCSVRows(w, buf, columns)
	if err = errors.Combine(err, closeColumns(columns)); err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}

// writeCSVRows appends the rows of the read in timestamp order, writing dst to w each
// time it fills. It returns the rows not yet written.
func writeCSVRows(w io.Writer, dst []byte, columns []*column) ([]byte, error) {
	for {
		var (
			first telem.TimeStamp
			found bool
		)
		for _, c := range columns {
			if t, ok := c.time(); ok && (!found || t < first) {
				first, found = t, true
			}
		}
		if !found {
			return dst, nil
		}
		dst = strconv.AppendInt(dst, int64(first), 10)
		for _, c := range columns {
			dst = append(dst, ',')
			t, ok := c.time()
			if !ok || t != first {
				continue
			}
			var err error
			if dst, err = appendCSVSample(dst, c); err != nil {
				return nil, err
			}
		}
		dst = append(dst, '\n')
		if len(dst) < csvFlushSize {
			continue
		}
		if _, err := w.Write(dst); err != nil {
			return nil, err
		}
		dst = dst[:0]
	}
}

// appendCSVSample appends the sample the column points at, and moves the column past
// it. Only valid when the column has a sample.
func appendCSVSample(dst []byte, c *column) ([]byte, error) {
	sample, n := c.sample()
	c.advance(n)
	start := len(dst)
	dst, err := telem.AppendSampleText(dst, c.dataType, sample)
	if err != nil {
		return nil, err
	}
	// Only variable-length text can hold a character that needs quoting.
	if c.size != 0 {
		return dst, nil
	}
	if len(dst) == start {
		return append(dst, `""`...), nil
	}
	return escapeCSVText(dst, start), nil
}

// csvFormulaPrefixes holds the first characters that make a spreadsheet read a text
// field as a formula.
const csvFormulaPrefixes = "=+-@\t\r"

// appendCSVText appends v as a text field. See escapeCSVText.
func appendCSVText(dst, v []byte) []byte {
	return escapeCSVText(append(dst, v...), len(dst))
}

// escapeCSVText quotes the text field that starts at dst[start] in place when needed.
// A field that a spreadsheet would run as a formula gets a leading ' and quotes, so
// the spreadsheet shows the text. A field that is only a decimal number cannot run, so
// it does not change. A field that already starts with ' also gets the guard when
// formula text follows its leading ' characters, so a reader that removes one ' gets
// the original field.
func escapeCSVText(dst []byte, start int) []byte {
	field := bytes.TrimLeft(dst[start:], "'")
	if len(field) > 0 && strings.IndexByte(csvFormulaPrefixes, field[0]) >= 0 &&
		!isCSVNumber(field) {
		return quoteCSVFieldAlways(slices.Insert(dst, start, '\''), start)
	}
	return quoteCSVField(dst, start)
}

// isCSVNumber returns true when v is a decimal number with an optional sign, fraction,
// and exponent, such as -12.5 or +1e-3.
func isCSVNumber(v []byte) bool {
	v = trimCSVSign(v)
	whole := skipCSVDigits(v)
	v = v[whole:]
	fraction := 0
	if len(v) > 0 && v[0] == '.' {
		fraction = skipCSVDigits(v[1:])
		v = v[1+fraction:]
	}
	if whole+fraction == 0 {
		return false
	}
	if len(v) > 0 && (v[0] == 'e' || v[0] == 'E') {
		v = trimCSVSign(v[1:])
		exponent := skipCSVDigits(v)
		if exponent == 0 {
			return false
		}
		v = v[exponent:]
	}
	return len(v) == 0
}

// trimCSVSign returns v without its leading + or -.
func trimCSVSign(v []byte) []byte {
	if len(v) > 0 && (v[0] == '+' || v[0] == '-') {
		return v[1:]
	}
	return v
}

// skipCSVDigits returns the number of decimal digits at the start of v.
func skipCSVDigits(v []byte) int {
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	return i
}

// quoteCSVField quotes the field that starts at dst[start] in place when it holds a
// comma, quote, or line break.
func quoteCSVField(dst []byte, start int) []byte {
	if !bytes.ContainsAny(dst[start:], ",\"\n\r") {
		return dst
	}
	return quoteCSVFieldAlways(dst, start)
}

// quoteCSVFieldAlways quotes the field that starts at dst[start] in place.
func quoteCSVFieldAlways(dst []byte, start int) []byte {
	var (
		end    = len(dst)
		quotes = bytes.Count(dst[start:], []byte{'"'})
	)
	dst = slices.Grow(dst, quotes+2)[:end+quotes+2]
	w := len(dst) - 1
	dst[w] = '"'
	for r := end - 1; r >= start; r-- {
		w--
		dst[w] = dst[r]
		if dst[r] == '"' {
			w--
			dst[w] = '"'
		}
	}
	dst[start] = '"'
	return dst
}
