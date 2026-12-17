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

	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
)

// csvFlushSize is the number of bytes the encoder accumulates before writing them out.
const csvFlushSize = 64 << 10

// NewCSVEncoder returns an encoder that writes a read as CSV. The header names a time
// column, then each data channel. A channel named "time" takes its name and key, such
// as "time (1048577)". Each row holds one stamp of the index channels of the read, in
// time order, and the samples of the data channels at that stamp. A data channel's cell
// holds its sample at the alignment of its index's sample, in the same domain, and is
// empty when its index or the channel has no sample there. An empty variable-length
// sample is written as "", so it differs from a missing one. A channel name, string,
// JSON, or bytes cell that starts with =, +, -, @, a tab, or a carriage return, and is
// not only a decimal number, gets a leading ' and quotes, so a spreadsheet does not run
// it as a formula. A cell that starts with ' gets one more ' when formula text follows
// its ' characters. A latest or earliest read holds only the newest or oldest rows. A
// read of a channel whose index it does not include, or a read under a limit reduction,
// fails before the first byte. A read that fails after the first byte truncates the
// body. ctx bounds the iterators the encoder opens.
func NewCSVEncoder(ctx context.Context) xhttp.Encoder { return csvEncoder{ctx: ctx} }

type csvEncoder struct{ ctx context.Context }

// ContentType implements http.Encoder.
func (csvEncoder) ContentType() string { return "text/csv" }

// Encode implements encoding.Encoder. It holds the whole read in memory, so prefer
// EncodeStream.
func (e csvEncoder) Encode(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := e.EncodeStream(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeStream implements encoding.Encoder. value must be a ReadResponse.
func (e csvEncoder) EncodeStream(w io.Writer, value any) error {
	res, err := readResponse(value)
	if err != nil {
		return err
	}
	groups, err := newCSVGroups(res)
	if err != nil {
		return err
	}
	columns := csvColumns(groups)
	if err = openColumns(e.ctx, res, columns); err != nil {
		return err
	}
	buf := append(make([]byte, 0, csvFlushSize), timeColumn...)
	for i := range groups {
		for _, c := range groups[i].columns[1:] {
			buf = append(buf, ',')
			buf = appendCSVText(buf, []byte(c.name))
		}
	}
	buf = append(buf, '\n')
	buf, err = writeCSVRows(w, buf, groups)
	if err = errors.Combine(err, closeColumns(columns)); err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}

// csvGroup holds the columns sharing an index channel. The first column is the index.
type csvGroup struct{ columns []column }

// newCSVGroups builds the columns of the response, grouped by index channel. It
// returns a validation error when the response leaves out the index of a channel or
// carries a limit reduction.
func newCSVGroups(res ReadResponse) ([]csvGroup, error) {
	indexGroups, err := groupByIndex(res)
	if err != nil {
		return nil, err
	}
	groups := make([]csvGroup, len(indexGroups))
	for i, channels := range indexGroups {
		groups[i].columns = make([]column, len(channels))
		for j, ch := range channels {
			groups[i].columns[j] = newColumn(ch)
			if j > 0 && ch.Name == timeColumn {
				groups[i].columns[j].name = keyedName(ch)
			}
		}
	}
	return groups, nil
}

// csvColumns returns a pointer to every column of groups.
func csvColumns(groups []csvGroup) []*column {
	var columns []*column
	for i := range groups {
		for j := range groups[i].columns {
			columns = append(columns, &groups[i].columns[j])
		}
	}
	return columns
}

// appendRow appends a comma and a cell for each data channel of the group's next row,
// and moves its columns past the samples of the row. A data channel's cell is empty
// unless its next sample shares the alignment of the index's, which a sample of another
// domain never does. It fails when a data channel's samples are on another clock. Only
// valid when the group has a row.
func (g *csvGroup) appendRow(dst []byte) ([]byte, error) {
	index := &g.columns[0]
	alignment := index.alignment()
	_, n := index.sample()
	index.advance(n)
	for i := 1; i < len(g.columns); i++ {
		dst = append(dst, ',')
		c := &g.columns[i]
		if _, n := c.sample(); n == 0 {
			continue
		}
		if err := c.clockError(index); err != nil {
			return nil, err
		}
		a := c.alignment()
		if a.DomainIndex() != alignment.DomainIndex() || a > alignment {
			continue
		}
		var err error
		if dst, err = appendCSVSample(dst, c); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

// writeCSVRows appends the rows of the read in timestamp order, writing dst to w each
// time it fills. It returns the rows not yet written.
func writeCSVRows(w io.Writer, dst []byte, groups []csvGroup) ([]byte, error) {
	for {
		var (
			first telem.TimeStamp
			found bool
		)
		for i := range groups {
			if t, ok := groups[i].columns[0].time(); ok && (!found || t < first) {
				first, found = t, true
			}
		}
		if !found {
			return dst, nil
		}
		dst = strconv.AppendInt(dst, int64(first), 10)
		for i := range groups {
			g := &groups[i]
			if t, ok := g.columns[0].time(); ok && t == first {
				var err error
				if dst, err = g.appendRow(dst); err != nil {
					return nil, err
				}
				continue
			}
			for range len(g.columns) - 1 {
				dst = append(dst, ',')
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

// appendCSVSample appends the sample the column points at, if it holds one, and moves
// the column past it.
func appendCSVSample(dst []byte, c *column) ([]byte, error) {
	sample, n := c.sample()
	if n == 0 {
		return dst, nil
	}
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
