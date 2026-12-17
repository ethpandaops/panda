package cli

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/config"
	"github.com/ethpandaops/panda/pkg/configpath"
)

type paramType int

const (
	paramString paramType = iota
	paramOptionalString
	paramBool
	paramPort
)

type configParam struct {
	Name        string
	Description string
	Path        string
	Type        paramType
	Value       string
	Original    string
	Default     any
}

type configCategory struct {
	Group       string
	Name        string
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

func snapshotOriginals(categories []configCategory) {
	for i := range categories {
		for j := range categories[i].Params {
			categories[i].Params[j].Original = categories[i].Params[j].Value
		}
	}
}

func buildOverrideMap(categories []configCategory, existing map[string]any) (map[string]any, error) {
	var fields []config.OverrideField

	for _, cat := range categories {
		for _, p := range cat.Params {
			val, err := parseParamValue(p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.Name, err)
			}

			defaultVal := p.Default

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

	return config.DeepMerge(existing, overrides), nil
}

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
