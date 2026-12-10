// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//go:build cgo

package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/bisoncraft/caribou/wallet/app"
)

// Config is the configuration for Caribou.
type Config struct {
	app.Config
	Kill      bool   `long:"kill" description:"Send a kill signal to a running instance and exit. This is not be supported on darwin"`
	LogStdout bool   `long:"stdout" description:"Log to stdout (in addition to the log file)"`
	Webview   string `long:"webview" description:"Opens a webview window pointing to the provided URL, or to a URL read from stdin if \"-\". Not supported on darwin. Does nothing else. Precludes applicability of any other settings."`
	// WebviewMonitor is set by caribou-desktop itself when it starts a
	// --webview process, so the window opens on the monitor the program was
	// launched from rather than the primary one.
	WebviewMonitor uint64 `long:"webview-monitor" description:"With --webview, the monitor to open the window on (Windows only; set by caribou-desktop itself)"`
	// Devtools turns on the webview's developer tools, for troubleshooting
	// with a user. They are off by default because anyone at the machine can
	// use them to run script in the unlocked app.
	Devtools bool `long:"devtools" description:"Enables the developer tools, including the JavaScript console, in the app window. Anyone at the machine can then run script in the unlocked app, so only turn this on while troubleshooting."`
}

func configure() (*Config, error) {
	// Pre-parse the command line options for one of a few CLI-only settings;
	// --appdata, --config, --help, or --version.
	cliCfg := Config{
		Config: app.DefaultConfig,
	}
	if err := app.ParseCLIConfig(&cliCfg); err != nil {
		return nil, err
	}

	// Show the version and exit if the version flag was specified.
	if cliCfg.ShowVer {
		fmt.Printf("%s version %s (Go version %s %s/%s)\n",
			appName, app.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		os.Exit(0)
	}

	appData, configPath := app.ResolveCLIConfigPaths(&cliCfg.Config)

	// The full config.
	cfg := Config{
		Config: app.DefaultConfig,
	}

	// Load additional config from file. CLI settings are reparsed to override
	// any settings parsed from file.
	if err := app.ParseFileConfig(configPath, &cfg); err != nil {
		return nil, err
	}

	// Resolve unset fields.
	return &cfg, app.ResolveConfig(appData, &cfg.Config)
}
