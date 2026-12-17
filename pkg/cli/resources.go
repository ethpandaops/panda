package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/operations"
	"github.com/ethpandaops/panda/pkg/serverapi"
)

var resourcesCmd = &cobra.Command{
	GroupID: groupDiscovery,
	Use:     "resources [uri]",
	Short:   "List and read server resources",
	Long: `List available server resources or read a specific resource by URI.

Resources expose datasource metadata, documentation, and guides that are
also available to MCP-connected clients.

Examples:
  panda resources
  panda resources panda://getting-started
  panda resources datasets://list
  panda resources read panda://getting-started
  panda resources read networks://active
  panda resources read clickhouse://tables/<cluster>/<database>
  panda resources -o json`,
	Args: cobra.MaximumNArgs(1),
	RunE: runResources,
}

var resourcesReadCmd = &cobra.Command{
	Use:     "read <uri>",
	Aliases: []string{"get"},
	Short:   "Read a resource by URI",
	Long: `Read a specific resource by its URI and print the content.

Examples:
  panda resources read panda://getting-started
  panda resources read networks://active
  panda resources read datasets://list -o json
  panda resources read datasources://clickhouse`,
	Args: cobra.ExactArgs(1),
	RunE: runResourcesRead,
}

var resourcesListCmd = adapt(&cobra.Command{
	Use:   "list",
	Short: "List available server resources",
	Args:  cobra.NoArgs,
}, operations.ResourcesList, func([]string) (struct{}, error) { return struct{}{}, nil }, printResources)

func init() {
	covers(resourcesReadCmd, operations.ResourcesRead.Definition)

	rootCmd.AddCommand(resourcesCmd)
	resourcesCmd.AddCommand(resourcesListCmd)
	resourcesCmd.AddCommand(resourcesReadCmd)
}

func runResources(cmd *cobra.Command, args []string) error {
	if len(args) == 1 {
		return runResourcesRead(cmd, args)
	}

	return resourcesListCmd.RunE(cmd, nil)
}

func printResources(response operations.Resources) error {
	sort.Slice(response.Resources, func(i, j int) bool {
		return response.Resources[i].URI < response.Resources[j].URI
	})

	if len(response.Resources) > 0 {
		fmt.Println("Resources:")

		for _, res := range response.Resources {
			desc := res.Description
			if desc == "" {
				desc = res.Name
			}

			fmt.Printf("  %-42s  %s\n", res.URI, desc)
		}
	}

	if len(response.Templates) > 0 {
		sort.Slice(response.Templates, func(i, j int) bool {
			return response.Templates[i].URITemplate < response.Templates[j].URITemplate
		})

		fmt.Println("\nTemplates:")

		for _, tmpl := range response.Templates {
			desc := tmpl.Description
			if desc == "" {
				desc = tmpl.Name
			}

			fmt.Printf("  %-42s  %s\n", tmpl.URITemplate, desc)
		}
	}

	fmt.Println("\nRead a resource: panda resources <uri>")

	return nil
}

func runResourcesRead(cmd *cobra.Command, args []string) error {
	response, err := readResource(commandContext(cmd), args[0])
	if err != nil {
		return err
	}

	if isJSON() {
		return printJSON(response)
	}

	fmt.Print(response.Content)

	return nil
}

func readResource(ctx context.Context, uri string) (*serverapi.ResourceResponse, error) {
	res, err := call(ctx, operations.ResourcesRead, operations.ResourcesReadArgs{URI: uri})

	var failed *apiError
	if errors.As(err, &failed) {
		return nil, formatResourceReadError(uri, failed.Status, failed.Body)
	}

	if err != nil {
		return nil, err
	}

	content, err := io.ReadAll(res.value.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", uri, err)
	}

	return &serverapi.ResourceResponse{URI: uri, MIMEType: res.value.ContentType, Content: string(content)}, nil
}
