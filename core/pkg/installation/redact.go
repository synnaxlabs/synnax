// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"go.yaml.in/yaml/v3"
)

// removed stands for a value that can be a secret, in a support file and in the files
// of a Copies.
const removed = "<removed>"

// GeneratedPassword starts the line in which a Core prints a root password that it
// generated. No support file or copy of a log has the rest of the line, because the log
// of the service manager can hold it.
const GeneratedPassword = "generated root password"

var generatedPassword = regexp.MustCompile("(" + GeneratedPassword + ").*")

// keys names keys of a config file. A key whose value is a list of objects names the
// keys of those objects, and has plainValue when a text can stand for an object.
type keys map[string]keys

// plainValue has upper case letters, so no key of a config file finds it: a lookup uses
// lower case.
const plainValue = "PLAIN VALUE"

// publicKeys names the keys of the config file of the Core that hold no secret. Only
// their values show, so the value of a new key, or of a key with a spelling mistake,
// does not show until the key is here.
var publicKeys = keys{
	"allow-key-reuse":                 nil,
	"api-key-max-lifetime":            nil,
	"auth-methods":                    nil,
	"auto-cert":                       nil,
	"background-disk-rate":            nil,
	"ca-cert":                         nil,
	"ca-key":                          nil,
	"certs-dir":                       nil,
	"check-reads":                     nil,
	"config":                          nil,
	"config-version":                  nil,
	ConsoleUpdatesKey:                 nil,
	"data":                            nil,
	"debug":                           nil,
	"disable-channel-name-validation": nil,
	"disable-integrations":            nil,
	"disk-reserve":                    nil,
	"enable-integrations":             nil,
	"fips":                            nil,
	"hsts-max-age":                    nil,
	"idempotency-ttl":                 nil,
	"insecure":                        nil,
	"key-algorithm":                   nil,
	"key-exchange":                    nil,
	"key-size":                        nil,
	"license-file":                    nil,
	"listen": {
		plainValue:       nil,
		"address":        nil,
		"advertise":      nil,
		"cert":           {"cert": nil, "key": nil, "source": nil},
		"loopback":       nil,
		"name":           nil,
		"networks":       nil,
		"plain-loopback": nil,
	},
	"log-file-compress":    nil,
	"log-file-max-age":     nil,
	"log-file-max-backups": nil,
	"log-file-max-size":    nil,
	"log-file-path":        nil,
	"mem":                  nil,
	"no-compression":       nil,
	"no-driver":            nil,
	"no-driver-download":   nil,
	"no-update-backup":     nil,
	"node-cert":            nil,
	"node-key":             nil,
	"oidc-providers": {
		"client-id":             nil,
		"issuer":                nil,
		"name":                  nil,
		"pictures-disabled":     nil,
		"user-creation-enabled": nil,
	},
	"profiler-port":         nil,
	"reset-secrets-key":     nil,
	"secrets-dir":           nil,
	"secrets-key-file":      nil,
	"session-idle-timeout":  nil,
	"slow-consumer-timeout": nil,
	"stop-on-stdin-close":   nil,
	"stream-part-size":      nil,
	"task-op-timeout":       nil,
	"task-poll-interval":    nil,
	"task-shutdown-timeout": nil,
	"task-worker-count":     nil,
	"username":              nil,
	"verbose":               nil,
	"version":               nil,
}

// redactor removes the secrets of a config file from a text.
type redactor struct{ secrets *strings.Replacer }

// minSecret is the length of the shortest value that redactor removes from a text. A
// shorter one can be a common word, and the gaps in the text would then show it.
const minSecret = 8

// redactConfig returns the config file in data with the value of each key that is not
// in publicKeys removed, and with no comments, which can hold an old value. It also
// returns a redactor for the removed values.
func redactConfig(data []byte) ([]byte, redactor, error) {
	var config map[string]any
	if yaml.Unmarshal(data, &config) != nil {
		// The error of the parser can quote a value.
		return nil, redactor{}, errors.New("the file is not valid YAML")
	}
	var values []string
	clean, err := yaml.Marshal(publicKeys.redact(config, &values))
	if err != nil {
		return nil, redactor{}, err
	}
	// The longest value goes first, because another can be a part of it.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, value := range values {
		if len(value) < minSecret {
			continue
		}
		pairs = append(pairs, value, removed)
		quoted, err := json.Marshal(value)
		if err != nil {
			return nil, redactor{}, err
		}
		if text := string(quoted[1 : len(quoted)-1]); text != value {
			pairs = append(pairs, text, removed)
		}
	}
	r := redactor{secrets: strings.NewReplacer(pairs...)}
	return r.redact(clean), r, nil
}

// redact returns data without the removed values of the config, and without a password
// that the Core generated.
func (r redactor) redact(data []byte) []byte {
	data = generatedPassword.ReplaceAll(data, []byte("${1}"+removed))
	if r.secrets == nil {
		return data
	}
	return []byte(r.secrets.Replace(string(data)))
}

// redact returns config with the value of each key outside k removed, and adds the
// removed values to values. The Core ignores the case of a key.
func (k keys) redact(config map[string]any, values *[]string) map[string]any {
	clean := make(map[string]any, len(config))
	for key, value := range config {
		below, public := k[strings.ToLower(key)]
		if !public {
			clean[key] = removeValue(value, values)
			continue
		}
		clean[key] = below.redactValue(value, values)
	}
	return clean
}

// redactValue returns the value of a public key, whose objects can have the keys k.
func (k keys) redactValue(value any, values *[]string) any {
	_, plain := k[plainValue]
	plain = plain || k == nil
	switch v := value.(type) {
	case nil, bool:
		return v
	case int, int64, uint64, float64:
		if plain {
			return v
		}
	case string:
		// No public value has more than one line, and a private key does.
		if plain && !strings.Contains(v, "\n") {
			return v
		}
	case []any:
		clean := make([]any, len(v))
		for i, item := range v {
			clean[i] = k.redactValue(item, values)
		}
		return clean
	case map[string]any:
		if k != nil {
			return k.redact(v, values)
		}
	}
	return removeValue(value, values)
}

// removeValue adds each text and number in value to values, and returns what stands in
// its place. An empty value stays, because it shows that the key has none.
func removeValue(value any, values *[]string) any {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		if v == "" {
			return v
		}
		// The Core can cut the space around a value, such as the line end of a block.
		*values = append(*values, strings.TrimSpace(v))
	case []any:
		for _, item := range v {
			removeValue(item, values)
		}
	case map[string]any:
		for _, item := range v {
			removeValue(item, values)
		}
	default:
		*values = append(*values, fmt.Sprint(v))
	}
	return removed
}
