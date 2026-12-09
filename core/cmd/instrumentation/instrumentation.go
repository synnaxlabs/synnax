// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package instrumentation holds the logging flags of the synnax command. It builds the
// instrumentation that the Core logs through from those flags.
package instrumentation

import (
	"log"
	"os"

	"github.com/samber/lo"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/api"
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
		fileEncoderConfig    = zap.NewProductionEncoderConfig()
		consoleOutput        = zapcore.Lock(os.Stdout)
		fileOutput           = zapcore.AddSync(&lumberjack.Logger{
			Filename:   viper.GetString(FlagLogFilePath),
			MaxSize:    viper.GetInt(FlagLogFileMaxSize),
			MaxBackups: viper.GetInt(FlagLogFileMaxBackups),
			MaxAge:     viper.GetInt(FlagLogFileMaxAge),
			Compress:   viper.GetBool(FlagLogFileCompress),
		})
		level = lo.Ternary(verbose, zap.DebugLevel, zap.InfoLevel)
	)
	if debug {
		opts = append(opts, zap.Development())
	}

	consoleEncoderConfig.EncodeLevel = zapcore.CapitalColorLevelEncoder
	consoleEncoderConfig.EncodeTime = zapcore.TimeEncoderOfLayout("01-02 15:04:05.000")
	consoleEncoderConfig.EncodeCaller = zapcore.ShortCallerEncoder

	fileEncoder := zapcore.NewJSONEncoder(fileEncoderConfig)
	consoleEncoder := zapcore.NewConsoleEncoder(consoleEncoderConfig)

	errs := api.NewErrorCodec()
	core := zapcore.NewTee(
		alamos.CustomZapCore(
			zapcore.NewCore(consoleEncoder, consoleOutput, level),
			errs,
		),
		alamos.CustomZapCore(zapcore.NewCore(fileEncoder, fileOutput, level), errs),
	)
	logger, err := alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(core, opts...),
	})
	if err != nil {
		return nil, err
	}
	zap.ReplaceGlobals(logger.Zap())
	return logger, nil
}
