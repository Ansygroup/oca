// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"ansy/oca/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	cfgFile string
	verbose bool
	output  string
)

var rootCmd = &cobra.Command{
	Use:          "oca",
	Short:        "Open Computer Agent (OCA) CLI",
	Long:         "Open Computer Agent (OCA) manages agent sandboxes, inference routing, and task execution.",
	SilenceUsage: true,
	CompletionOptions: cobra.CompletionOptions{
		HiddenDefaultCmd: true,
	},
}

func Execute() {
	config.ApplyLegacyEnv()
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig)

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default ~/.oca/config.yaml)")
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "verbose output")
	rootCmd.PersistentFlags().StringVarP(&output, "output", "o", "text", "output format (text|json)")
}

func initConfig() {
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		viper.AddConfigPath(filepath.Join(home, config.DirName))
		viper.SetConfigName("config")
		viper.SetConfigType("yaml")
	}
	viper.SetDefault("service_release_api_url", defaultServiceReleaseAPIURL)
	viper.SetDefault("service_package_s3_base_uri", defaultServicePackageS3URI)
	_ = viper.BindEnv("service_package_s3_base_uri", servicePackageS3URIEnv, "SERVICE_PACKAGE_S3_BASE_URI")
	viper.AutomaticEnv()
	_ = viper.ReadInConfig()
}
