// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/synnaxlabs/arc/parser"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
)

// textSitePrefix starts the key of each staged text site. It does not start with
// renamePrefix, so StagedRenames reads no site.
const textSitePrefix = "sy_v63_staged_text_site/"

// TextSite is a place in stored text that the upgrade warns about: a reference that it
// left on the old name of a renamed channel, a name with a '-', a line that was only a
// value or that Arc now rejects, or a cast.
type TextSite struct {
	// Holder is the resource whose text holds the reference: a calculated channel or an
	// Arc.
	Holder resource.ID `json:"holder"`
	// Function is the key of the graph function whose body holds the reference, or
	// empty when the text is not the body of a graph function.
	Function string `json:"function,omitempty"`
	// Name is the old name, and NewName the new name of the channel.
	Name    string `json:"name"`
	NewName string `json:"new_name"`
	// Line counts from 1, and Column counts characters from 0.
	Line   int `json:"line"`
	Column int `json:"column"`
	// Captured is true when a symbol that the text declares also takes the old name at
	// the reference. BesideCapture is true when another reference of the text is
	// captured, so the upgrade kept this one with it. Both are unset when the text does
	// not parse or bind.
	Captured      bool `json:"captured"`
	BesideCapture bool `json:"beside_capture,omitempty"`
	// Dash is set on a name with a '-' whose reading the upgrade warns about.
	Dash Dash `json:"dash,omitempty"`
	// Unused is set on a line that was only a value and that the upgrade changed. The
	// site then has no Name.
	Unused Unused `json:"unused,omitempty"`
	// Rejected is the error of a line that Arc now rejects and the upgrade kept. The
	// site then has no Name.
	Rejected string `json:"rejected,omitempty"`
	// Cast is set on a cast. The site then has no names.
	Cast *Cast `json:"cast,omitempty"`
}

// Report returns the message and the description of the warning about s, in the text of
// the resource named holder.
func (s TextSite) Report(holder string) (message, description string) {
	noun := "calculated channel"
	if s.Holder.Type == resource.TypeArc {
		noun = "Arc"
	}
	if s.Function != "" {
		noun = fmt.Sprintf("function %q of %s", s.Function, noun)
	}
	where := fmt.Sprintf("The text of %s %q", noun, holder)
	at := fmt.Sprintf("line %d, column %d", s.Line, s.Column+1)
	if s.Rejected != "" {
		return "Kept a line that Arc no longer accepts", fmt.Sprintf(
			"%s does not compile: %s, at %s. The upgrade found no text that does the "+
				"same, so it kept the line. Edit the line.",
			where, s.Rejected, at,
		)
	}
	if s.Unused == UnusedKept {
		return "Changed a line that is only a value", fmt.Sprintf(
			"%s had a line that is only a value, at %s, which Arc no longer accepts. "+
				"The upgrade gave the value to a new name, so the text does the "+
				"same. If you do not need the value, delete the line.",
			where, at,
		)
	}
	if s.Unused == UnusedSampled {
		return "Changed when a line of a stage runs", fmt.Sprintf(
			"%s had a line that is only a value, at %s, which Arc no longer accepts. "+
				"The value ran in each cycle while its stage was active. It now runs "+
				"when a channel that it reads gets new samples. If you do not need the "+
				"value, delete the line.",
			where, at,
		)
	}
	if s.Cast != nil {
		return s.Cast.report(where, at)
	}
	spaced := strings.ReplaceAll(s.Name, "-", " - ")
	switch s.Dash {
	case DashName:
		return "Read a name with a dash as a channel", fmt.Sprintf(
			"%s holds %q, first at %s. The upgrade read it as the channel, and put it "+
				"in quotes. It could also be a subtraction, because each part of it "+
				"names something. If you meant to subtract, write %s there.",
			where, s.Name, at, spaced,
		)
	case DashMinus:
		return "Read a name with a dash as a subtraction", fmt.Sprintf(
			"%s holds %q, first at %s. The upgrade read it as the subtraction %s, "+
				"although a channel has that name. To use the channel, write %s there, "+
				"or its path when the channel is in a folder.",
			where, s.Name, at, spaced, parser.QuotePath(s.Name),
		)
	case DashGraph:
		return "Kept a name with a dash in text", fmt.Sprintf(
			"%s uses %q, a function of the graph or an input or an output of one, "+
				"first at %s. Arc now reads the dash as a minus, and the upgrade did "+
				"not change the text. Rename it in the graph without the dash, then "+
				"write the new name in the text.",
			where, s.Name, at,
		)
	default:
		return s.reportKept(noun, holder, at)
	}
}

// reportKept is Report for a site with no Dash, in the text of the noun named holder.
func (s TextSite) reportKept(noun, holder, at string) (message, description string) {
	why, fix := "the text does not parse, or its names do not bind",
		"Edit the text so that it reads the channel."
	switch {
	case s.Captured:
		why = "a symbol that the text declares later also holds that name"
		fix = "To use the symbol, declare it above that line. To use the channel, " +
			"rename the symbol, then write the new name, or its path when the " +
			"channel is in a folder."
	case s.BesideCapture:
		why = "the upgrade keeps a whole text when a symbol that it declares holds " +
			"the name of one of its reads"
	}
	if s.Name == s.NewName {
		return "Kept a channel name without quotes in text", fmt.Sprintf(
			"The text of %s %q uses channel %q without quotes at %s. The upgrade did "+
				"not add them, because %s. To use the channel, write %s there, or its "+
				"path when the channel is in a folder.",
			noun, holder, s.Name, at, why, parser.QuotePath(s.Name),
		)
	}
	return "Kept an old channel name in text", fmt.Sprintf(
		"The upgrade renamed channel %q to %q, but the text of %s %q still reads the "+
			"old name at %s, because %s. %s",
		s.Name, s.NewName, noun, holder, at, why, fix,
	)
}

// kind tells apart the sites with no Name that one place can have, such as a line that
// was only a value and that starts with a cast.
func (s TextSite) kind() string {
	switch {
	case s.Unused != "":
		return "unused"
	case s.Rejected != "":
		return "rejected"
	case s.Cast != nil:
		return "cast"
	}
	return ""
}

func textSiteKey(s TextSite) []byte {
	return fmt.Appendf(
		nil,
		"%s%s/%s/%d:%d/%s/%s",
		textSitePrefix,
		s.Holder,
		s.Function,
		s.Line,
		s.Column,
		s.kind(),
		s.Name,
	)
}

// stageTextSite records site for the report and the path pass of the upgrade.
func stageTextSite(ctx context.Context, tx kv.ReadWriter, site TextSite) error {
	value, err := json.Marshal(site)
	if err != nil {
		return err
	}
	return tx.Set(ctx, textSiteKey(site), value)
}

// StagedTextSites returns each staged site, in key order.
func StagedTextSites(r kv.Reader) (sites []TextSite, err error) {
	iter, err := r.OpenIterator(kv.IterPrefix([]byte(textSitePrefix)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	for iter.First(); iter.Valid(); iter.Next() {
		var s TextSite
		if err = json.Unmarshal(iter.Value(), &s); err != nil {
			return nil, errors.Wrapf(
				err,
				"staged text site %q",
				bytes.TrimPrefix(iter.Key(), []byte(textSitePrefix)),
			)
		}
		sites = append(sites, s)
	}
	return sites, iter.Error()
}

// StagedOldNames returns the old names of renamed channels that the staged sites leave
// in the text of each holder. Another channel can hold such a name after the upgrade.
func StagedOldNames(r kv.Reader) (map[resource.ID]set.Set[string], error) {
	sites, err := StagedTextSites(r)
	if err != nil {
		return nil, err
	}
	held := make(map[resource.ID]set.Set[string])
	for _, s := range sites {
		if s.Name == s.NewName {
			continue
		}
		if names, ok := held[s.Holder]; ok {
			names.Add(s.Name)
		} else {
			held[s.Holder] = set.New(s.Name)
		}
	}
	return held, nil
}

// ClearTextSites deletes each staged text site.
func ClearTextSites(ctx context.Context, tx kv.ReadWriter) error {
	sites, err := StagedTextSites(tx)
	if err != nil {
		return err
	}
	for _, s := range sites {
		if err = tx.Delete(ctx, textSiteKey(s)); err != nil {
			return err
		}
	}
	return nil
}
