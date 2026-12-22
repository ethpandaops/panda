package server

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/ethpandaops/cartographoor/pkg/discovery"

	"github.com/ethpandaops/panda/pkg/operations"
)

const networksUnavailable = "network inventory not available"

func (s *service) networkBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.NetworkList, s.networkList),
		operations.Bind(operations.NetworkGet, s.networkGet),
		operations.Bind(operations.NetworkGroup, s.networkGroup),
	}
}

func (s *service) networkList(_ context.Context, args operations.NetworkListArgs) (operations.Networks, error) {
	if s.cartographoorClient == nil {
		return operations.Networks{}, operations.NewError(http.StatusServiceUnavailable, networksUnavailable)
	}

	networks := s.cartographoorClient.GetActiveNetworks()
	if args.Active != nil && !*args.Active {
		networks = s.cartographoorClient.GetAllNetworks()
	}

	groupIndex := s.networkGroupIndex()

	items := make([]operations.NetworkSummary, 0, len(networks))

	for id, network := range networks {
		group := groupIndex[id]
		if args.DevnetsOnly && group == "" {
			continue
		}

		items = append(items, operations.NetworkSummary{
			ID:          id,
			Name:        network.Name,
			ChainID:     network.ChainID,
			Status:      network.Status,
			IsDevnet:    group != "",
			DevnetGroup: group,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].ID < items[j].ID
	})

	return operations.Networks{
		Networks:           items,
		Groups:             sortedDevnetGroups(s.cartographoorClient.GetActiveGroups()),
		ActiveDevnetGroups: s.cartographoorClient.GetActiveGroups(),
	}, nil
}

func (s *service) networkGet(_ context.Context, args operations.NetworkGetArgs) (operations.Network, error) {
	if s.cartographoorClient == nil {
		return operations.Network{}, operations.NewError(http.StatusServiceUnavailable, networksUnavailable)
	}

	network, ok := s.cartographoorClient.GetNetwork(args.Network)
	if !ok {
		return operations.Network{}, operations.NewError(http.StatusNotFound, "network not found: "+args.Network+". Use network.list to list current ids.")
	}

	return buildNetworkDetail(args.Network, s.networkGroupIndex()[args.Network], network), nil
}

func (s *service) networkGroup(_ context.Context, args operations.NetworkGroupArgs) (operations.DevnetGroup, error) {
	if s.cartographoorClient == nil {
		return operations.DevnetGroup{}, operations.NewError(http.StatusServiceUnavailable, networksUnavailable)
	}

	networks, ok := s.cartographoorClient.GetGroup(args.Group)
	if !ok {
		groups := strings.Join(s.cartographoorClient.GetGroups(), ", ")

		return operations.DevnetGroup{}, operations.NewError(http.StatusNotFound, "devnet group not found: "+args.Group+". Available groups: "+groups)
	}

	items := make([]operations.NetworkSummary, 0, len(networks))

	for id, network := range networks {
		items = append(items, operations.NetworkSummary{
			ID:          id,
			Name:        network.Name,
			ChainID:     network.ChainID,
			Status:      network.Status,
			IsDevnet:    true,
			DevnetGroup: args.Group,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].ID < items[j].ID
	})

	return operations.DevnetGroup{Group: args.Group, Networks: items}, nil
}

func (s *service) networkGroupIndex() map[string]string {
	index := make(map[string]string)

	for _, group := range s.cartographoorClient.GetGroups() {
		networks, ok := s.cartographoorClient.GetGroup(group)
		if !ok {
			continue
		}

		for id := range networks {
			index[id] = group
		}
	}

	return index
}

func buildNetworkDetail(id, group string, network discovery.Network) operations.Network {
	detail := operations.Network{
		ID:               id,
		Name:             network.Name,
		ChainID:          network.ChainID,
		Status:           network.Status,
		IsDevnet:         group != "",
		DevnetGroup:      group,
		Description:      network.Description,
		Repository:       network.Repository,
		Forks:            buildNetworkForks(network.Forks),
		Clients:          networkImages(clientImages(network.Images)),
		Tools:            networkImages(toolImages(network.Images)),
		Endpoints:        networkEndpoints(network.ServiceURLs),
		BlobSchedule:     networkBlobSchedule(network.BlobSchedule),
		Links:            networkLinks(network.Links),
		NodeInventoryURL: networkNodeInventoryURL(network),
		HiveURL:          network.HiveURL,
	}

	if network.GenesisConfig != nil {
		detail.GenesisTime = network.GenesisConfig.GenesisTime
		detail.GenesisDelay = network.GenesisConfig.GenesisDelay
	}

	return detail
}

func buildNetworkForks(forks *discovery.ForksConfig) *operations.NetworkForks {
	if forks == nil || (len(forks.Consensus) == 0 && len(forks.Execution) == 0) {
		return nil
	}

	result := &operations.NetworkForks{}

	if len(forks.Consensus) > 0 {
		result.Consensus = make(map[string]operations.NetworkConsensusFork, len(forks.Consensus))
		for name, fork := range forks.Consensus {
			result.Consensus[name] = operations.NetworkConsensusFork{
				Epoch:             fork.Epoch,
				Timestamp:         fork.Timestamp,
				MinClientVersions: fork.MinClientVersions,
			}
		}
	}

	if len(forks.Execution) > 0 {
		result.Execution = make(map[string]operations.NetworkExecutionFork, len(forks.Execution))
		for name, fork := range forks.Execution {
			result.Execution[name] = operations.NetworkExecutionFork{
				Block:     fork.Block,
				Timestamp: fork.Timestamp,
			}
		}
	}

	return result
}

func networkBlobSchedule(schedule []discovery.BlobSchedule) []operations.NetworkBlobSchedule {
	if len(schedule) == 0 {
		return nil
	}

	result := make([]operations.NetworkBlobSchedule, 0, len(schedule))
	for _, entry := range schedule {
		result = append(result, operations.NetworkBlobSchedule{Epoch: entry.Epoch, Timestamp: entry.Timestamp, MaxBlobsPerBlock: entry.MaxBlobsPerBlock})
	}

	return result
}

func networkLinks(links []discovery.Link) []operations.NetworkLink {
	if len(links) == 0 {
		return nil
	}

	result := make([]operations.NetworkLink, 0, len(links))
	for _, link := range links {
		result = append(result, operations.NetworkLink{Title: link.Title, URL: link.URL})
	}

	return result
}

func clientImages(images *discovery.Images) []discovery.ClientImage {
	if images == nil {
		return nil
	}

	return images.Clients
}

func toolImages(images *discovery.Images) []discovery.ToolImage {
	if images == nil {
		return nil
	}

	return images.Tools
}

func networkImages[T discovery.ClientImage | discovery.ToolImage](images []T) []operations.NetworkImage {
	if len(images) == 0 {
		return nil
	}

	result := make([]operations.NetworkImage, 0, len(images))

	for _, image := range images {
		switch v := any(image).(type) {
		case discovery.ClientImage:
			result = append(result, operations.NetworkImage{Name: v.Name, Version: v.Version})
		case discovery.ToolImage:
			result = append(result, operations.NetworkImage{Name: v.Name, Version: v.Version})
		}
	}

	return result
}

func networkEndpoints(urls *discovery.ServiceURLs) map[string]string {
	if urls == nil {
		return nil
	}

	candidates := map[string]string{
		"rpc":             urls.JSONRPC,
		"beacon":          urls.BeaconRPC,
		"explorer":        urls.Explorer,
		"beacon_explorer": urls.BeaconExplorer,
		"dora":            urls.Dora,
		"forky":           urls.Forky,
		"tracoor":         urls.Tracoor,
		"cbt":             urls.Cbt,
		"cbt_api":         urls.CbtApi,
		"faucet":          urls.Faucet,
		"checkpoint_sync": urls.CheckpointSync,
		"blobscan":        urls.Blobscan,
		"blob_archive":    urls.BlobArchive,
		"assertoor":       urls.Assertoor,
		"spamoor":         urls.Spamoor,
		"upgradoor":       urls.Upgradoor,
		"syncoor":         urls.Syncoor,
		"buildoor":        urls.Buildoor,
		"ethstats":        urls.Ethstats,
		"forkmon":         urls.Forkmon,
		"devnet_spec":     urls.DevnetSpec,
	}

	result := make(map[string]string, len(candidates))

	for role, url := range candidates {
		if url != "" {
			result[role] = url
		}
	}

	if len(result) == 0 {
		return nil
	}

	return result
}

func networkNodeInventoryURL(network discovery.Network) string {
	if network.GenesisConfig == nil {
		return ""
	}

	for _, cfg := range network.GenesisConfig.API {
		if strings.Contains(cfg.Path, "/nodes/inventory") || strings.Contains(cfg.URL, "/nodes/inventory") {
			return cfg.URL
		}
	}

	return ""
}

func sortedDevnetGroups(groups map[string][]string) []string {
	names := make([]string, 0, len(groups))

	for name, networks := range groups {
		if len(networks) > 0 {
			names = append(names, name)
		}
	}

	sort.Strings(names)

	return names
}
