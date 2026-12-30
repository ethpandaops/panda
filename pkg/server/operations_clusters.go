package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ethpandaops/panda/pkg/clusters"
	"github.com/ethpandaops/panda/pkg/grant"
	"github.com/ethpandaops/panda/pkg/kubectl"
	"github.com/ethpandaops/panda/pkg/operations"
)

type clusterAccess struct {
	runner *clusters.Runner
	caller clusters.Caller
}

func (s *service) clusterBindings() []operations.Binding {
	return []operations.Binding{
		operations.Bind(operations.KubectlRead, func(ctx context.Context, args operations.KubectlArgs) (operations.CommandOutput, error) {
			return runKubectl(ctx, args, operations.Read)
		}),
		operations.Bind(operations.KubectlRun, func(ctx context.Context, args operations.KubectlArgs) (operations.CommandOutput, error) {
			return runKubectl(ctx, args, operations.Trigger)
		}),
		operations.Bind(operations.SSHRun, runSSH),
	}
}

func (s *service) connectionClusters(conn *grant.Connection) *clusterAccess {
	if s.clusters == nil || conn.ClusterToken == nil || !conn.Permissions.Feature(grant.FeatureClusters) {
		return nil
	}

	return &clusterAccess{runner: s.clusters, caller: clusters.Caller{
		Principal: conn.Principal, Username: conn.Username, Connection: conn.GrantID, Token: conn.ClusterToken,
	}}
}

func clusterAccessFrom(ctx context.Context) (*clusterAccess, error) {
	if auth, ok := authorityFrom(ctx); ok && auth.clusters != nil {
		return auth.clusters, nil
	}

	return nil, operations.NewError(http.StatusNotFound, "this server runs no cluster commands; on your own machine, use panda kubectl and panda ssh")
}

func runKubectl(ctx context.Context, args operations.KubectlArgs, effect operations.Effect) (operations.CommandOutput, error) {
	access, err := clusterAccessFrom(ctx)
	if err != nil {
		return operations.CommandOutput{}, err
	}

	command, err := kubectl.Parse(args.Command)

	switch {
	case err != nil:
		err = fmt.Errorf("%w: %w", clusters.ErrInvalid, err)
	case command.Changes && effect == operations.Read:
		err = fmt.Errorf("%w: kubectl exec and delete have side effects; run them with %s and the trigger tool", clusters.ErrInvalid, operations.KubectlRun.ID)
	case !command.Changes && effect == operations.Trigger:
		err = fmt.Errorf("%w: this kubectl command only reads; run it with %s and the query tool", clusters.ErrInvalid, operations.KubectlRead.ID)
	}

	if err != nil {
		return commandOutput(clusters.Output{}, access.runner.Refuse(access.caller, "kubectl", args.Cluster, args.Command, err))
	}

	return commandOutput(access.runner.Kubectl(ctx, access.caller, args.Cluster, command, seconds(args.TimeoutSeconds)))
}

func runSSH(ctx context.Context, args operations.SSHRunArgs) (operations.CommandOutput, error) {
	access, err := clusterAccessFrom(ctx)
	if err != nil {
		return operations.CommandOutput{}, err
	}

	return commandOutput(access.runner.SSH(ctx, access.caller, args.Cluster, args.Host, args.Command, seconds(args.TimeoutSeconds)))
}

func seconds(n int) time.Duration {
	return time.Duration(min(n, int(clusters.MaxTimeout/time.Second))) * time.Second
}

func commandOutput(output clusters.Output, err error) (operations.CommandOutput, error) {
	var signIn *clusters.SignInRequired

	switch {
	case err == nil:
		return operations.CommandOutput(output), nil
	case errors.As(err, &signIn):
		return operations.CommandOutput{}, operations.NewError(http.StatusPreconditionRequired, signIn.Error())
	case errors.Is(err, clusters.ErrInvalid):
		return operations.CommandOutput{}, operations.NewError(http.StatusBadRequest, err.Error())
	case errors.Is(err, clusters.ErrBusy):
		return operations.CommandOutput{}, operations.NewError(http.StatusTooManyRequests, err.Error())
	case errors.Is(err, clusters.ErrRefused):
		return operations.CommandOutput{}, operations.NewError(http.StatusForbidden, err.Error())
	default:
		return operations.CommandOutput{}, operations.NewError(http.StatusBadGateway, err.Error())
	}
}
