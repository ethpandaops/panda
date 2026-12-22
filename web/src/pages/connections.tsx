import { Link } from "@tanstack/react-router";
import { PencilIcon, PlugIcon } from "lucide-react";
import { useState } from "react";
import { AgentAvatar } from "@/components/agent-avatar";
import { AgentHost } from "@/components/agent-identity";
import { PageHeader } from "@/components/page-header";
import { PermissionChecklist } from "@/components/permission-checklist";
import { PermissionChips } from "@/components/permission-chips";
import { RequireSession } from "@/components/require-session";
import { ErrorState, PageState } from "@/components/states";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { Connection, Permissions } from "@/lib/api";
import {
  useRevokeAll,
  useRevokeConnection,
  useUpdatePermissions,
} from "@/lib/connection-mutations";
import { formatDate, formatDateTime, formatNumber, plural, relativeTime } from "@/lib/format";
import { hasAnyPermission, normalizePermissions, samePermissions } from "@/lib/permissions";
import { useAccess, useConnections } from "@/lib/queries";

export function ConnectionsPage() {
  return (
    <RequireSession fallback={<ConnectionsSkeleton />}>{() => <Connections />}</RequireSession>
  );
}

function Connections() {
  const query = useConnections();
  const [editing, setEditing] = useState<Connection | null>(null);
  const [revoking, setRevoking] = useState<Connection | null>(null);
  const [revokingAll, setRevokingAll] = useState(false);
  const revoke = useRevokeConnection();
  const revokeAll = useRevokeAll();

  if (query.isPending) return <ConnectionsSkeleton />;
  if (query.isError) {
    return (
      <>
        <Header />
        <ErrorState
          title="Couldn't load your connections"
          error={query.error}
          onRetry={() => void query.refetch()}
        />
      </>
    );
  }

  const connections = query.data.connections;

  return (
    <>
      <ClusterSignInResult />
      <Header
        actions={
          connections.length > 0 ? (
            <Button
              variant="outline"
              size="sm"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
              onClick={() => setRevokingAll(true)}
            >
              Revoke all
            </Button>
          ) : null
        }
      />

      {connections.length === 0 ? (
        <div className="rounded-md border border-dashed">
          <PageState
            icon={PlugIcon}
            title="No agents connected"
            description="When you approve an agent, it appears here. You can change what it can do or revoke it at any time."
          >
            <Button asChild variant="outline" size="sm">
              <Link to="/">Connect an agent</Link>
            </Button>
          </PageState>
        </div>
      ) : (
        <>
          <div className="hidden overflow-hidden rounded-md border bg-card md:block">
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="h-10 pl-5">Agent</TableHead>
                  <TableHead className="h-10">Permissions</TableHead>
                  <TableHead className="h-10">Connected</TableHead>
                  <TableHead className="h-10">Last used</TableHead>
                  <TableHead className="h-10 text-right">Calls (7d)</TableHead>
                  <TableHead className="h-10 pr-5">
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {connections.map((c) => (
                  <TableRow key={c.id} className="h-[72px] hover:bg-muted/30">
                    <TableCell className="pl-5">
                      <AgentCell connection={c} />
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center gap-1.5">
                        <div>
                          <PermissionChips permissions={c.permissions} />
                          <ClustersApproved connection={c} />
                        </div>
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              variant="ghost"
                              size="icon-xs"
                              className="text-muted-foreground hover:text-foreground"
                              aria-label={`Edit permissions for ${c.agent.name}`}
                              onClick={() => setEditing(c)}
                            >
                              <PencilIcon />
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>Edit permissions</TooltipContent>
                        </Tooltip>
                      </div>
                    </TableCell>
                    <TableCell>
                      <time dateTime={c.created_at} title={formatDateTime(c.created_at)}>
                        {formatDate(c.created_at)}
                      </time>
                    </TableCell>
                    <TableCell>
                      <LastUsed connection={c} />
                    </TableCell>
                    <TableCell className="text-right tabular-nums">
                      {formatNumber(c.calls_7d)}
                    </TableCell>
                    <TableCell className="pr-5 text-right">
                      <Button
                        variant="ghost"
                        size="sm"
                        className="-mr-2 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                        aria-label={`Revoke ${c.agent.name}`}
                        onClick={() => setRevoking(c)}
                      >
                        Revoke
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>

          <ul className="space-y-3 md:hidden">
            {connections.map((c) => (
              <li key={c.id} className="rounded-md border bg-card p-4">
                <AgentCell connection={c} />
                <dl className="mt-4 grid grid-cols-3 gap-x-4 gap-y-3 text-sm">
                  <div className="col-span-3">
                    <dt className="text-xs text-muted-foreground">Permissions</dt>
                    <dd className="mt-1">
                      <PermissionChips permissions={c.permissions} />
                      <ClustersApproved connection={c} />
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-muted-foreground">Last used</dt>
                    <dd className="mt-0.5">
                      <LastUsed connection={c} />
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-muted-foreground">Calls (7d)</dt>
                    <dd className="mt-0.5 tabular-nums">{formatNumber(c.calls_7d)}</dd>
                  </div>
                  <div>
                    <dt className="text-xs text-muted-foreground">Connected</dt>
                    <dd className="mt-0.5">{formatDate(c.created_at)}</dd>
                  </div>
                </dl>
                <div className="mt-4 grid grid-cols-2 gap-2">
                  <Button variant="outline" size="sm" onClick={() => setEditing(c)}>
                    Edit permissions
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    className="text-destructive hover:text-destructive"
                    onClick={() => setRevoking(c)}
                  >
                    Revoke
                  </Button>
                </div>
              </li>
            ))}
          </ul>

          <p className="mt-4 text-[13px] text-muted-foreground">
            {plural(connections.length, "agent")} connected. Access ends automatically after a
            period of inactivity.
          </p>
        </>
      )}

      <EditPermissionsDialog connection={editing} onClose={() => setEditing(null)} />

      <AlertDialog open={revoking !== null} onOpenChange={(open) => !open && setRevoking(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke {revoking?.agent.name}?</AlertDialogTitle>
            <AlertDialogDescription>
              It will lose access to panda immediately. To use it again, you'll need to connect and
              approve it again.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => revoking && revoke.mutate(revoking)}
            >
              Revoke access
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={revokingAll} onOpenChange={setRevokingAll}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke all agents?</AlertDialogTitle>
            <AlertDialogDescription>
              {plural(connections.length, "agent")} will lose access to panda immediately. This
              can't be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction variant="destructive" onClick={() => revokeAll.mutate()}>
              Revoke all
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

const clusterResults: Record<string, { title: string; description: string; failed?: boolean }> = {
  ready: {
    title: "Cluster access is on",
    description:
      "Go back to your agent and ask it to run the command again. This stays on while the agent keeps using it. To end it, edit or revoke the agent below.",
  },
  denied: {
    title: "Cluster access wasn't approved",
    description: "Open the link from your agent again to approve it.",
    failed: true,
  },
  failed: {
    title: "Turning on cluster access didn't work",
    description: "Open the link from your agent to try again.",
    failed: true,
  },
};

function ClusterSignInResult() {
  const result = clusterResults[new URLSearchParams(window.location.search).get("clusters") ?? ""];
  if (!result) return null;
  return (
    <Alert variant={result.failed ? "warning" : "default"} className="mb-6">
      <AlertTitle>{result.title}</AlertTitle>
      <AlertDescription>{result.description}</AlertDescription>
    </Alert>
  );
}

function Header({ actions }: { actions?: React.ReactNode }) {
  return (
    <PageHeader
      title="Connections"
      description="Agents that can use panda as you."
      actions={actions}
    />
  );
}

function ConnectionsSkeleton() {
  return (
    <>
      <Header />
      <div className="overflow-hidden rounded-md border bg-card">
        <div className="h-10 border-b bg-muted/30" />
        {[0, 1, 2].map((i) => (
          <div key={i} className="flex items-center gap-3 border-b px-5 py-4 last:border-b-0">
            <Skeleton className="size-9 rounded-lg" />
            <div className="space-y-2">
              <Skeleton className="h-4 w-28" />
              <Skeleton className="h-3 w-20" />
            </div>
            <Skeleton className="ml-auto h-5 w-24 rounded-full" />
          </div>
        ))}
      </div>
    </>
  );
}

function AgentCell({ connection }: { connection: Connection }) {
  const { agent } = connection;
  return (
    <div className="flex min-w-0 items-center gap-3">
      <AgentAvatar agent={agent} />
      <div className="min-w-0">
        <div className="truncate text-sm leading-5 font-medium">{agent.name}</div>
        <div className="mt-0.5 flex h-5 items-center gap-1.5">
          <AgentHost agent={agent} />
          {agent.kind === "device" ? (
            <span className="text-xs text-muted-foreground">Device code</span>
          ) : null}
        </div>
      </div>
    </div>
  );
}

function ClustersApproved({ connection }: { connection: Connection }) {
  const approved = connection.clusters_approved_at;
  if (!approved) return null;
  return (
    <p className="mt-1.5 text-xs text-muted-foreground">
      kubectl and SSH approved{" "}
      <time dateTime={approved} title={formatDateTime(approved)}>
        {formatDate(approved)}
      </time>
    </p>
  );
}

function LastUsed({ connection }: { connection: Connection }) {
  const content = connection.last_used_at ? (
    <time dateTime={connection.last_used_at}>{relativeTime(connection.last_used_at)}</time>
  ) : (
    <span className="text-muted-foreground">Never</span>
  );
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          tabIndex={0}
          className="cursor-default rounded-sm text-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
        >
          {content}
        </span>
      </TooltipTrigger>
      <TooltipContent>
        {connection.last_used_at ? `${formatDateTime(connection.last_used_at)}. ` : ""}
        Expires {formatDate(connection.expires_at)} if unused.
      </TooltipContent>
    </Tooltip>
  );
}

function EditPermissionsDialog({
  connection,
  onClose,
}: {
  connection: Connection | null;
  onClose: () => void;
}) {
  return (
    <Dialog open={connection !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex max-h-[calc(100dvh-2rem)] flex-col sm:max-w-md">
        {connection ? (
          <EditPermissionsForm key={connection.id} connection={connection} onClose={onClose} />
        ) : null}
      </DialogContent>
    </Dialog>
  );
}

function EditPermissionsForm({
  connection,
  onClose,
}: {
  connection: Connection;
  onClose: () => void;
}) {
  const access = useAccess();
  const [selected, setSelected] = useState<Permissions>(connection.permissions);
  const update = useUpdatePermissions();
  const permissions = access.data ? normalizePermissions(selected, access.data) : null;
  const original = access.data ? normalizePermissions(connection.permissions, access.data) : null;
  const empty = permissions === null || !hasAnyPermission(permissions);
  const unchanged =
    permissions === null || original === null || samePermissions(permissions, original);

  return (
    <form
      className="flex min-h-0 flex-col"
      onSubmit={(e) => {
        e.preventDefault();
        if (!permissions) return;
        update.mutate({ connection, permissions });
        onClose();
      }}
    >
      <DialogHeader>
        <div className="flex items-center gap-3">
          <AgentAvatar agent={connection.agent} />
          <div className="min-w-0 text-left">
            <DialogTitle>{connection.agent.name}</DialogTitle>
            <DialogDescription className="mt-0.5">Choose what this agent can do.</DialogDescription>
          </div>
        </div>
      </DialogHeader>
      <div className="-mx-6 mt-5 min-h-0 overflow-y-auto border-y px-6 py-5">
        {access.isPending ? (
          <div className="space-y-6" aria-busy>
            <div>
              <Skeleton className="h-4 w-12" />
              <Skeleton className="mt-3 h-48 w-full rounded-lg" />
            </div>
            <div>
              <Skeleton className="h-4 w-16" />
              <Skeleton className="mt-3 h-24 w-full rounded-lg" />
            </div>
          </div>
        ) : access.isError ? (
          <ErrorState
            title="Couldn't load your access"
            error={access.error}
            onRetry={() => void access.refetch()}
          />
        ) : (
          <PermissionChecklist access={access.data} value={selected} onChange={setSelected} />
        )}
      </div>
      {access.data && empty ? (
        <p className="mt-3 text-[13px] text-muted-foreground">
          An agent needs at least one permission. To remove its access, revoke it instead.
        </p>
      ) : null}
      <DialogFooter className="mt-5">
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" disabled={empty || unchanged}>
          Save
        </Button>
      </DialogFooter>
    </form>
  );
}
