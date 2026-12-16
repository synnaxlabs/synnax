// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package instrumentation holds the logging flags of the synnax command. It builds the
// instrumentation that the Core logs through from those flags. The Core logs to
// standard output, and also to a file when the log file path flag is set.
package instrumentation

import (
	"log"
	"os"
	"path/filepath"

	"github.com/samber/lo"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// Configure configures the instrumentation for the application. Configure requires
// access to Viper to parse flags.
func Configure() alamos.Instrumentation {
	logger, err := configureLogger()
	if err != nil {
		log.Fatal(err)
	}
	return alamos.New("sy", alamos.WithLogger(logger))
}

func configureLogger() (*alamos.Logger, error) {
	var (
		verbose = viper.GetBool(FlagVerbose)
		debug   = viper.GetBool(FlagDebug)
		opts    = []zap.Option{
			zap.AddStacktrace(zap.ErrorLevel),
			zap.AddCaller(),
		}
		consoleEncoderConfig = zap.NewProductionEncoderConfig()
		level                = lo.Ternary(verbose, zap.DebugLevel, zap.InfoLevel)
		errs                 = api.NewErrorCodec()
	)
	if debug {
		opts = append(opts, zap.Development())
	}

	consoleEncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	consoleEncoderConfig.EncodeTime = zapcore.TimeEncoderOfLayout("01-02 15:04:05.000")
	consoleEncoderConfig.EncodeCaller = zapcore.ShortCallerEncoder
	cores := []zapcore.Core{alamos.CustomZapCore(
		zapcore.NewCore(
			zapcore.NewConsoleEncoder(consoleEncoderConfig),
			zapcore.Lock(os.Stdout),
			level,
		),
		errs,
	)}

	if path := viper.GetString(FlagLogFilePath); path != "" {
		if err := secret.CreateDir(filepath.Dir(path)); err != nil {
			return nil, err
		}
		fileOutput := zapcore.AddSync(&lumberjack.Logger{
			Filename:   path,
			MaxSize:    viper.GetInt(FlagLogFileMaxSize),
			MaxBackups: viper.GetInt(FlagLogFileMaxBackups),
			MaxAge:     viper.GetInt(FlagLogFileMaxAge),
			Compress:   viper.GetBool(FlagLogFileCompress),
		})
		fileEncoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
		cores = append(cores, alamos.CustomZapCore(
			zapcore.NewCore(fileEncoder, fileOutput, level),
			errs,
		))
	}

	logger, err := alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(zapcore.NewTee(cores...), opts...),
	})
	if err != nil {
		return nil, err
	}
	zap.ReplaceGlobals(logger.Zap())
	return logger, nil
}
