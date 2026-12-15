// Command gen generates the devnet service operations in modules/devnet from
// the OpenAPI specs listed in specs/services.yaml. With -sync it first
// downloads each service's upstream spec at its pinned ref, converting
// Swagger 2.0 to OpenAPI 3.0. See specs/README.md.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type config struct {
	Services []serviceConfig `yaml:"services"`
}

type serviceConfig struct {
	Name     string                 `yaml:"name"`
	Title    string                 `yaml:"title"`
	Spec     string                 `yaml:"spec"`
	Upstream *upstream              `yaml:"upstream"`
	Exclude  map[string]string      `yaml:"exclude"`
	Commands map[string]string      `yaml:"commands"`
	Tables   map[string]tableConfig `yaml:"tables"`
}

type tableConfig struct {
	Rows    []string `yaml:"rows"`
	Columns []string `yaml:"columns"`
}

type upstream struct {
	Repository string `yaml:"repository"`
	Ref        string `yaml:"ref"`
	Path       string `yaml:"path"`
}

func main() {
	specs := flag.String("specs", "specs", "directory holding services.yaml and the specs")
	out := flag.String("out", "modules/devnet", "directory of the generated Go files")
	sync := flag.Bool("sync", false, "download the upstream specs before generating")
	flag.Parse()

	if err := run(*specs, *out, *sync); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(specsDir, outDir string, sync bool) error {
	data, err := os.ReadFile(filepath.Join(specsDir, "services.yaml"))
	if err != nil {
		return err
	}

	var cfg config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("services.yaml: %w", err)
	}

	if sync {
		for _, svc := range cfg.Services {
			if svc.Upstream == nil {
				continue
			}

			if err := syncSpec(filepath.Join(specsDir, svc.Spec), *svc.Upstream); err != nil {
				return fmt.Errorf("syncing %s: %w", svc.Name, err)
			}
		}
	}

	services := make([]service, 0, len(cfg.Services))

	for _, svcCfg := range cfg.Services {
		svc, err := loadService(filepath.Join(specsDir, svcCfg.Spec), svcCfg)
		if err != nil {
			return fmt.Errorf("%s: %w", svcCfg.Name, err)
		}

		for _, s := range svc.skipped {
			fmt.Printf("%s: skipped %s\n", svc.Name, s)
		}

		services = append(services, svc)
	}

	return writeGoFiles(outDir, specsDir, services)
}
