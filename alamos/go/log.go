// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package alamos

import (
	"reflect"
	"slices"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// LoggerConfig is the config for a Logger.
type LoggerConfig struct {
	// ZapConfig builds the underlying zap.Logger when ZapLogger is nil. For a no-op
	// logger, use a nil *Logger.
	//
	// [OPTIONAL] - Required when ZapLogger is nil.
	ZapConfig zap.Config
	// ZapLogger provides a custom zap logger to override the default logger defined
	// in ZapConfig.
	//
	// [OPTIONAL]
	ZapLogger *zap.Logger
}

var _ config.Config[LoggerConfig] = LoggerConfig{}

// Validate implements config.Config.
func (c LoggerConfig) Validate() error { return nil }

// Override implements config.Config.
func (c LoggerConfig) Override(other LoggerConfig) LoggerConfig {
	c.ZapConfig = override.If(
		c.ZapConfig,
		other.ZapConfig,
		!reflect.ValueOf(other.ZapConfig).IsZero(),
	)
	c.ZapLogger = override.Nil(c.ZapLogger, other.ZapLogger)
	return c
}

// Logger wraps a zap.Logger. A nil Logger does no logging.
type Logger struct {
	zap *zap.Logger
}

// NewLogger creates a new Logger with the given configuration.
func NewLogger(configs ...LoggerConfig) (*Logger, error) {
	cfg, err := config.New(LoggerConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	l := &Logger{}
	if cfg.ZapLogger != nil {
		l.zap = cfg.ZapLogger
	} else {
		z, err := cfg.ZapConfig.Build()
		if err != nil {
			return nil, err
		}
		l.zap = z
	}
	l.zap = l.zap.WithOptions(zap.AddCallerSkip(1))
	return l, nil
}

// Zap returns the underlying zap Logger.
func (l *Logger) Zap() *zap.Logger {
	return l.zap
}

func (l *Logger) child(meta InstrumentationMeta) (nl *Logger) {
	if l != nil {
		nl = &Logger{zap: l.zap.Named(meta.Key)}
	}
	return nl
}

// Debug logs a message at the Debug level with the given fields.
func (l *Logger) Debug(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.Debug(msg, fields...)
	}
}

func (l *Logger) Named(name string) *Logger {
	if l != nil {
		return &Logger{zap: l.zap.Named(name)}
	}
	return nil
}

// Debugf logs a message at the Debug level using the given format. This is a slower
// method that should not be used in hot paths.
func (l *Logger) Debugf(format string, args ...any) {
	if l != nil {
		l.zap.Sugar().Debugf(format, args...)
	}
}

// Info logs a message at the Info level with the given fields.
func (l *Logger) Info(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.Info(msg, fields...)
	}
}

// Infof logs a message at the Info level using the given format. This is a slower
// method that should not be used in hot paths.
func (l *Logger) Infof(format string, args ...any) {
	if l != nil {
		l.zap.Sugar().Infof(format, args...)
	}
}

// Warn logs a message at the Warn level with the given fields.
func (l *Logger) Warn(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.Warn(msg, fields...)
	}
}

// Error logs a message at the Error level with the given fields.
func (l *Logger) Error(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.Error(msg, fields...)
	}
}

// Fatal logs a message at the Fatal level with the given fields and then exits the
// process with status code 1.
func (l *Logger) Fatal(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.Fatal(msg, fields...)
	}
}

// DPanic logs a message with the given fields that panics in development mode and logs
// to the Error level in production mode.
func (l *Logger) DPanic(msg string, fields ...zap.Field) {
	if l != nil {
		l.zap.DPanic(msg, fields...)
	}
}

func (l *Logger) WithOptions(opts ...zap.Option) *Logger {
	if l != nil {
		return &Logger{zap: l.zap.WithOptions(opts...)}
	}
	return nil
}

// CustomZapCore wraps core so that it drops the stack traces of errors that errs
// reports as expected.
func CustomZapCore(core zapcore.Core, errs *errors.Codec) zapcore.Core {
	return customCore{c: core, errs: errs}
}

type customCore struct {
	c    zapcore.Core
	errs *errors.Codec
}

var _ zapcore.Core = (*customCore)(nil)

// Enabled implements zapcore.Core.
func (c customCore) Enabled(level zapcore.Level) bool { return c.c.Enabled(level) }

// With implements zapcore.Core.
func (c customCore) With(
	fields []zapcore.Field,
) zapcore.Core {
	return &customCore{c: c.c.With(fields), errs: c.errs}
}

// Check implements zapcore.Core.
func (c customCore) Check(
	entry zapcore.Entry,
	entry2 *zapcore.CheckedEntry,
) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return entry2.AddCore(entry, c)
	}
	return c.c.Check(entry, entry2)
}

// Sync implements zapcore.Core.
func (c customCore) Sync() error { return c.c.Sync() }

// Write implements zapcore.Core.
func (c customCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	var (
		toRemove   = -1
		cloned     bool
		expected   bool
		unexpected bool
		errStack   string
	)
	for i, field := range fields {
		if field.Key == "caller" && field.Type == zapcore.StringType &&
			len(field.String) > 0 {
			entry.Caller = zapcore.EntryCaller{Defined: true, File: field.String}
			toRemove = i
			continue
		}
		if field.Type != zapcore.ErrorType {
			continue
		}
		err, ok := field.Interface.(error)
		if !ok {
			continue
		}
		if !c.errs.Expected(err) {
			// An error with no stack of its own keeps the stack of the log call.
			if s := errors.GetStackTrace(err).String(); s != "" {
				errStack = s
			}
			unexpected = true
			continue
		}
		expected = true
		// A plain string field drops the stack trace that zap adds as errorVerbose.
		if !cloned {
			fields, cloned = slices.Clone(fields), true
		}
		fields[i] = zap.String(field.Key, err.Error())
	}
	if errStack != "" {
		entry.Stack = errStack
	} else if expected && !unexpected {
		entry.Stack = ""
	}
	if toRemove >= 0 {
		// Zap can write the same fields to another core, so delete from a copy.
		fields = slices.Delete(slices.Clone(fields), toRemove, toRemove+1)
	}
	return c.c.Write(entry, fields)
}
