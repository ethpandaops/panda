package cli

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
)

// paramType describes how a config parameter is edited.
type paramType int

const (
	paramString         paramType = iota // free-text input
	paramOptionalString                  // free-text input (empty allowed)
	paramBool                            // toggle
	paramPort                            // port number (1-65535)
)

// configParam describes a single configurable setting.
type configParam struct {
	Name        string
	Description string
	Path        string // dot-separated YAML path for the override map
	Type        paramType
	Value       string // current value as a string (editable)
	Original    string // value at load time (for change detection)
	Default     any    // base default for override map (omit if unchanged)
}

// configCategory groups related config parameters under a named group.
type configCategory struct {
	Group       string // top-level group (e.g. "Sandbox", "Server", "Modules")
	Name        string // category name within the group (e.g. "Execution", "Sessions")
	Description string
	Params      []*configParam
}

var configTUICmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     "config",
	Short:   "Configure panda settings",
	Long: `Open an interactive editor to configure panda settings.

Changes are saved to config.user.yaml and survive 'panda init' and 'panda upgrade'.
The server must be restarted for changes to take effect.`,
	RunE: runConfigTUI,
}

func init() {
	rootCmd.AddCommand(configTUICmd)
}

func runConfigTUI(cmd *cobra.Command, _ []string) error {
	resolvedPath, err := configpath.ResolveAppConfigPath(cfgFile)
	if err != nil {
		return fmt.Errorf("no config found — run 'panda init' first: %w", err)
	}

	userPath := config.UserConfigPath(resolvedPath)

	cfg, err := config.LoadWithUserOverrides(resolvedPath)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	existingOverrides, err := config.LoadUserConfigMap(userPath)
	if err != nil {
		return fmt.Errorf("loading user overrides: %w", err)
	}

	proxyURLPath := "proxy.url"

	baseUsesProxyList, err := config.BaseUsesProxyList(resolvedPath)
	if err != nil {
		return fmt.Errorf("detecting proxy config shape: %w", err)
	}

	if baseUsesProxyList {
		proxyURLPath = "proxies.0.url"
	}

	categories := buildCategories(cfg, proxyURLPath)

	display := newConfigDisplay(categories, resolvedPath, userPath, existingOverrides)
	display.run()

	if !display.saved {
		fmt.Println("No changes saved.")
		return nil
	}

	fmt.Printf("\nConfiguration saved to %s\n", userPath)

	// Offer to restart the server.
	compose := resolveComposeFile()
	if _, err := os.Stat(compose); os.IsNotExist(err) {
		fmt.Println("Run 'panda server restart' to apply changes.")
		return nil
	}

	if promptConfirm("Restart server to apply changes?") {
		fmt.Println("Restarting server...")

		return runComposeAndWait(
			commandContext(cmd),
			compose,
			[]string{"restart"},
			defaultServerHealthWaitTimeout,
		)
	}

	fmt.Println("Run 'panda server restart' to apply changes.")

	return nil
}

// buildCategories creates the configurable parameter categories from the current config.
func buildCategories(cfg *config.Config, proxyURLPath string) []configCategory {
	return []configCategory{
		{
			Group:       "Server",
			Name:        "Connection",
			Description: "Configure the panda server, proxy connection, and observability settings.",
			Params: []*configParam{
				{
					Name:        "Server Port",
					Description: "Port the panda server listens on.\n\nDefault: 2480. Changing this also requires updating your docker-compose port mapping.",
					Path:        "server.port",
					Type:        paramPort,
					Value:       strconv.Itoa(cfg.Server.Port),
					Default:     2480,
				},
				{
					Name:        "Proxy URL",
					Description: "URL of the credential proxy server.\n\nThis is where the server sends credentialed upstream requests.",
					Path:        proxyURLPath,
					Type:        paramString,
					Value:       cfg.Proxy.URL,
					Default:     "http://localhost:18081",
				},
				{
					Name:        "Metrics Port",
					Description: "Port for the Prometheus metrics endpoint.\n\nDefault: 2490.",
					Path:        "observability.metrics_port",
					Type:        paramPort,
					Value:       strconv.Itoa(cfg.Observability.MetricsPort),
					Default:     2490,
				},
			},
		},
		{
			Group:       "Modules",
			Name:        "Consensus Specs",
			Description: "Configure how ethereum/consensus-specs are fetched from GitHub.\n\nSpec documents and protocol constants are indexed for semantic search.",
			Params: []*configParam{
				{
					Name:        "Repository",
					Description: "GitHub owner/repo to fetch consensus specs from.\n\nChange this to point at a fork, e.g. \"myorg/consensus-specs\".\n\nDefault: ethereum/consensus-specs",
					Path:        "consensus_specs.repository",
					Type:        paramString,
					Value:       cfg.ConsensusSpecs.Repository,
					Default:     "ethereum/consensus-specs",
				},
				{
					Name:        "Ref",
					Description: "Git ref (branch, tag, or commit SHA) to fetch.\n\nLeave empty to track the latest GitHub release automatically.\n\nExamples: dev, v1.5.0-alpha.10, electra",
					Path:        "consensus_specs.ref",
					Type:        paramOptionalString,
					Value:       cfg.ConsensusSpecs.Ref,
					Default:     "",
				},
			},
		},
	}
}

// snapshotOriginals saves the current Value as Original for all params (for change detection).
func snapshotOriginals(categories []configCategory) {
	for i := range categories {
		for j := range categories[i].Params {
			categories[i].Params[j].Original = categories[i].Params[j].Value
		}
	}
}

// buildOverrideMap creates the override map from current param values.
func buildOverrideMap(categories []configCategory, existing map[string]any) (map[string]any, error) {
	var fields []config.OverrideField

	for _, cat := range categories {
		for _, p := range cat.Params {
			val, err := parseParamValue(p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.Name, err)
			}

			defaultVal := p.Default

			// If the user actively changed this param, always include it in the
			// override map — even if the new value matches the base default.
			// This ensures "reset to default" correctly overrides a previously
			// saved user value in config.user.yaml.
			if p.Value != p.Original {
				defaultVal = nil
			}

			fields = append(fields, config.OverrideField{
				Path:    p.Path,
				Value:   val,
				Default: defaultVal,
			})
		}
	}

	overrides := config.BuildOverrideMap(fields)

	// Deep-merge onto a copy of existing overrides to preserve fields not in the TUI.
	return config.DeepMerge(existing, overrides), nil
}

// parseParamValue converts a param's string Value to its typed form.
func parseParamValue(p *configParam) (any, error) {
	switch p.Type {
	case paramBool:
		return strconv.ParseBool(p.Value)
	case paramPort:
		n, err := strconv.Atoi(p.Value)
		if err != nil {
			return nil, err
		}

		if n < 1 || n > 65535 {
			return nil, fmt.Errorf("port must be between 1 and 65535")
		}

		return n, nil
	default:
		return p.Value, nil
	}
}

// validateParamValue returns an error message if the value is invalid for the
// given param type, or empty string if valid.
func validateParamValue(pt paramType, value string) string {
	switch pt {
	case paramPort:
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 65535 {
			return "Must be 1-65535"
		}
	case paramString:
		if value == "" {
			return "Cannot be empty"
		}
	}

	return ""
}

// changedParams returns all params whose Value differs from Original.
func changedParams(categories []configCategory) []*configParam {
	var changed []*configParam

	for _, cat := range categories {
		for _, p := range cat.Params {
			if p.Value != p.Original {
				changed = append(changed, p)
			}
		}
	}

	return changed
}
