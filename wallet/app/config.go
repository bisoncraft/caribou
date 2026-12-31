// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

package app

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/bisoncraft/caribou/util"
	"github.com/bisoncraft/caribou/wallet/appserver"
	"github.com/bisoncraft/caribou/wallet/core"
	"github.com/bisoncraft/caribou/wallet/intents"
	"github.com/bisoncraft/caribou/wallet/rhea"
	"github.com/decred/dcrd/dcrutil/v4"
	"github.com/jessevdk/go-flags"
)

const (
	defaultMainnetHost = "127.0.0.1"
	defaultTestnetHost = "127.0.0.2"
	defaultSimnetHost  = "127.0.0.3"
	defaultWebPort     = "5758"
	defaultLogLevel    = "debug"
	configFilename     = "caribou.conf"
)

var (
	defaultApplicationDirectory = dcrutil.AppDataDir("caribou", false)
	defaultConfigPath           = filepath.Join(defaultApplicationDirectory, configFilename)
)

// CoreConfig encapsulates the settings specific to core.Core.
type CoreConfig struct {
	DBPath   string `long:"db" description:"Database path. The database will be created if it does not exist."`
	Onion    string `long:"onion" description:"Proxy for .onion addresses, if torproxy not set (eg. 127.0.0.1:9050)."`
	TorProxy string `long:"torproxy" description:"Connect via TOR (eg. 127.0.0.1:9050)."`
	// Net is a derivative field set by ResolveConfig.
	Net util.Network

	NoAutoWalletLock bool `long:"no-wallet-lock" description:"Disable locking of wallets on shutdown or logout. Use this if you want your external wallets to stay unlocked after closing the app."`

	IntentsAPI        string `long:"intentsapi" description:"Override the NEAR Intents 1Click API base URL, e.g. for the simnet mock server. Ignored on mainnet. On simnet, defaults to the util/testing/one-click harness."`
	IntentsSigningKey string `long:"intentssigningkey" description:"Override the pinned 1Click quote-signing public key (base58, optional ed25519: prefix). Ignored on mainnet. On simnet, defaults to the simnet mock's dev key."`
}

// WebConfig encapsulates the configuration needed for the web server.
type WebConfig struct {
	WebAddr     string `long:"webaddr" description:"HTTP server address"`
	WebTLS      bool   `long:"webtls" description:"Use a self-signed certificate for HTTPS with the web server. This is implied for a publicly routable (not loopback or private subnet) webaddr. When changing webaddr, you mean need to delete web.cert and web.key."`
	SiteDir     string `long:"sitedir" description:"Path to the UI bundle directory (e.g. desktop) to serve with --no-embed-site. Unspecified = default is good in most cases."`
	NoEmbedSite bool   `long:"no-embed-site" description:"Use on-disk UI files instead of embedded resources. For development purposes."`
	HTTPProfile bool   `long:"httpprof" description:"Start HTTP profiler on /pprof."`
	Tor         bool   `long:"tor" description:"Enable tor hidden service"`

	CapabilityGate bool `long:"capabilitygate" description:"Require a per-launch token to reach the web server, for desktop shells. The URL printed at startup carries it, and a URL without it gets nothing. Not for use from a browser: the token changes on every start."`
}

// LogConfig encapsulates the logging-related settings.
type LogConfig struct {
	LogPath    string `long:"logpath" description:"A file to save app logs"`
	DebugLevel string `long:"log" description:"Logging level {trace, debug, info, warn, error, critical}"`
	LocalLogs  bool   `long:"loglocal" description:"Use local time zone time stamps in log entries."`
}

// Config is the common application configuration definition. This composite
// struct captures the configuration needed for core and the web server, as
// well as some application-level directives.
type Config struct {
	CoreConfig
	WebConfig
	LogConfig
	// AppData and ConfigPath should be parsed from the command-line,
	// as it makes no sense to set these in the config file itself. If no values
	// are assigned, defaults will be used.
	AppData    string `long:"appdata" description:"Path to application directory."`
	ConfigPath string `long:"config" description:"Path to an INI configuration file."`
	// Testnet and Simnet are used to set the derivative CoreConfig.Net
	// util.Network field.
	Testnet    bool   `long:"testnet" description:"use testnet"`
	Simnet     bool   `long:"simnet" description:"use simnet"`
	Name       string `long:"name" description:"Name for this wallet instance. When set, the network data directory is <appdata>/<network>/<name> instead of <appdata>/<network>."`
	NoWeb      bool   `long:"noweb" description:"disable the web server."`
	CPUProfile string `long:"cpuprofile" description:"File for CPU profiling."`
	ShowVer    bool   `short:"V" long:"version" description:"Display version information and exit"`
	Language   string `long:"lang" description:"BCP 47 tag for preferred language, e.g. en-GB, fr, zh-CN"`
}

// Web creates a configuration for the webserver. This is a Config method
// instead of a WebConfig method because Language is an app-level setting used
// by both core and the web server.
func (cfg *Config) Web(c *core.Core, log util.Logger, utc bool) *appserver.Config {
	addr := cfg.WebAddr
	host, _, err := net.SplitHostPort(addr)
	if err == nil && host != "" {
		addr = host
	} else {
		// If SplitHostPort failed, IPv6 addresses may still have brackets.
		addr = strings.Trim(addr, "[]")
	}
	ip := net.ParseIP(addr)

	var certFile, keyFile string
	if cfg.WebTLS || (ip != nil && !ip.IsLoopback() && !ip.IsPrivate()) || (ip == nil && addr != "localhost") {
		certFile = filepath.Join(cfg.AppData, "web.cert")
		keyFile = filepath.Join(cfg.AppData, "web.key")
	}

	return &appserver.Config{
		DataDir:         filepath.Join(cfg.AppData, "srv"),
		Core:            c,
		Addr:            cfg.WebAddr,
		CustomSiteDir:   cfg.SiteDir,
		Logger:          log,
		UTC:             utc,
		CertFile:        certFile,
		KeyFile:         keyFile,
		NoEmbed:         cfg.NoEmbedSite,
		HttpProf:        cfg.HTTPProfile,
		AppVersion:      Version,
		Language:        cfg.Language,
		Tor:             cfg.Tor,
		MainLogFilePath: cfg.LogPath,
		CapabilityGate:  cfg.CapabilityGate,
	}
}

// Core creates a core.Core configuration. This is a Config method
// instead of a CoreConfig method because Language is an app-level setting used
// by both core and the web server.
func (cfg *Config) Core(log util.Logger) *core.Config {
	c := &core.Config{
		DBPath:            cfg.DBPath,
		Net:               cfg.Net,
		Logger:            log,
		Onion:             cfg.Onion,
		TorProxy:          cfg.TorProxy,
		Language:          cfg.Language,
		NoAutoWalletLock:  cfg.NoAutoWalletLock,
		IntentsBaseURL:    cfg.IntentsAPI,
		IntentsSigningKey: cfg.IntentsSigningKey,
	}
	if cfg.Net == util.Simnet && cfg.IntentsAPI != "" {
		c.RheaTest = simnetRhea(cfg.IntentsAPI)
	}
	return c
}

// simnetRhea points the lending engine at the RHEA world the simnet mock
// (util/testing/one-click) serves beside its 1Click API: the simulated
// deployment, its NEAR RPC, which also serves archival reads, its relayer
// API and its data service. Nothing on simnet reaches mainnet.
func simnetRhea(mockURL string) *core.RheaTestConfig {
	base := strings.TrimSuffix(mockURL, "/")
	dep := *rhea.Simnet
	dep.RelayerAPI = base + "/rhea/relayer"
	dep.HistoryAPI = base + "/rhea/data"
	rpc := []string{base + "/rhea/rpc"}
	return &core.RheaTestConfig{Deployment: &dep, RPCEndpoints: rpc, ArchivalEndpoints: rpc}
}

var DefaultConfig = Config{
	AppData:    defaultApplicationDirectory,
	ConfigPath: defaultConfigPath,
	LogConfig:  LogConfig{DebugLevel: defaultLogLevel},
}

// ParseCLIConfig parses the command-line arguments into the provided struct
// with go-flags tags. If the --help flag has been passed, the struct is
// described back to the terminal and the program exits using os.Exit.
func ParseCLIConfig(cfg any) error {
	preParser := flags.NewParser(cfg, flags.HelpFlag|flags.PassDoubleDash)
	_, flagerr := preParser.Parse()

	if flagerr != nil {
		e, ok := flagerr.(*flags.Error)
		if !ok || e.Type != flags.ErrHelp {
			preParser.WriteHelp(os.Stderr)
		}
		if ok && e.Type == flags.ErrHelp {
			preParser.WriteHelp(os.Stdout)
			os.Exit(0)
		}
		return flagerr
	}
	return nil
}

// ResolveCLIConfigPaths resolves the app data directory path and the
// configuration file path from the CLI config, (presumably parsed with
// ParseCLIConfig).
func ResolveCLIConfigPaths(cfg *Config) (appData, configPath string) {
	// If the app directory has been changed, replace shortcut chars such
	// as "~" with the full path.
	if cfg.AppData != defaultApplicationDirectory {
		cfg.AppData = util.CleanAndExpandPath(cfg.AppData)
		// If the app directory has been changed, but the config file path hasn't,
		// reform the config file path with the new directory.
		if cfg.ConfigPath == defaultConfigPath {
			cfg.ConfigPath = filepath.Join(cfg.AppData, configFilename)
		}
	}
	cfg.ConfigPath = util.CleanAndExpandPath(cfg.ConfigPath)
	return cfg.AppData, cfg.ConfigPath
}

// ParseFileConfig parses the INI file into the provided struct with go-flags
// tags. The CLI args are then parsed, and take precedence over the file values.
func ParseFileConfig(path string, cfg any) error {
	parser := flags.NewParser(cfg, flags.Default)
	err := flags.NewIniParser(parser).ParseFile(path)
	if err != nil {
		if _, ok := err.(*os.PathError); !ok {
			fmt.Fprintln(os.Stderr, err)
			parser.WriteHelp(os.Stderr)
			return err
		}
		// Missing file is not an error.
	}

	// Parse command line options again to ensure they take precedence.
	_, err = parser.Parse()
	if err != nil {
		if e, ok := err.(*flags.Error); !ok || e.Type != flags.ErrHelp {
			parser.WriteHelp(os.Stderr)
		}
		return err
	}
	return nil
}

// ResolveConfig sets derivative fields of the Config struct using the specified
// app data directory (presumably returned from ResolveCLIConfigPaths). Some
// unset values are given defaults.
func ResolveConfig(appData string, cfg *Config) error {
	if cfg.Simnet && cfg.Testnet {
		return fmt.Errorf("simnet and testnet cannot both be specified")
	}

	cfg.AppData = appData

	if cfg.Name != "" && (strings.ContainsAny(cfg.Name, `/\`) || cfg.Name == "." || cfg.Name == "..") {
		return fmt.Errorf("invalid name %q: must be a simple directory name", cfg.Name)
	}

	switch {
	case cfg.Testnet:
		cfg.Net = util.Testnet
	case cfg.Simnet:
		cfg.Net = util.Simnet
	default:
		cfg.Net = util.Mainnet
	}
	defaultDBPath, defaultLogPath := setNet(cfg.NetDir())
	defaultHost := DefaultHostByNetwork(cfg.Net)

	// If web server address not set, use network specific default.
	if cfg.WebAddr == "" {
		cfg.WebAddr = net.JoinHostPort(defaultHost, defaultWebPort)
	}

	if cfg.DBPath == "" {
		cfg.DBPath = defaultDBPath
	}

	if cfg.LogPath == "" {
		cfg.LogPath = defaultLogPath
	}

	// On simnet, default the 1Click API to the local mock harness
	// (util/testing/one-click), which signs quotes with a deterministic
	// dev key. The lending engine uses the same mock's RHEA world (see
	// Core).
	if cfg.Net == util.Simnet {
		if cfg.IntentsAPI == "" {
			cfg.IntentsAPI = "http://127.0.0.1:17781"
		}
		if cfg.IntentsSigningKey == "" {
			cfg.IntentsSigningKey = intents.SimnetSigningKey
		}
	}

	return nil
}

// NetDir returns the network-specific data directory. When Name is set, an
// instance-specific subdirectory of the network directory is used instead.
// AppData and Net must be resolved before calling.
func (cfg *Config) NetDir() string {
	netDirectory := filepath.Join(cfg.AppData, cfg.Net.String())
	if cfg.Name != "" {
		netDirectory = filepath.Join(netDirectory, cfg.Name)
	}
	return netDirectory
}

// setNet creates the network directory and some network specific files. It
// returns a suggested path for the database file and a log file. If using a
// file rotator, the directory of the log filepath as parsed by filepath.Dir is
// suitable for use.
func setNet(netDirectory string) (dbPath, logPath string) {
	logDirectory := filepath.Join(netDirectory, "logs")
	logFilename := filepath.Join(logDirectory, "caribou.log")
	err := os.MkdirAll(netDirectory, 0700)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create net directory: %v\n", err)
		os.Exit(1)
	}
	err = os.MkdirAll(logDirectory, 0700)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create log directory: %v\n", err)
		os.Exit(1)
	}
	return filepath.Join(netDirectory, "coredb"), logFilename
}

// DefaultHostByNetwork accepts configured network and returns the network
// specific default host
func DefaultHostByNetwork(network util.Network) string {
	switch network {
	case util.Testnet:
		return defaultTestnetHost
	case util.Simnet:
		return defaultSimnetHost
	default:
		return defaultMainnetHost
	}
}
