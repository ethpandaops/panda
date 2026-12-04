import { useMutation, useQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { ClockIcon } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { ConsentPanel, ConsentShell, type Decision } from "@/components/consent-panel";
import { ConsentSkeleton } from "@/components/consent-skeleton";
import { RequireSession } from "@/components/require-session";
import { ErrorState, PageState, Spinner } from "@/components/states";
import { api, ApiError, queryKeys, type Permissions, type Session } from "@/lib/api";

export function ConsentPage() {
  const { requestId } = useParams({ from: "/consent/$requestId" });
  return (
    <RequireSession fallback={<ConsentSkeleton />}>
      {(session) => <Consent key={requestId} requestId={requestId} session={session} />}
    </RequireSession>
  );
}

function Consent({ requestId, session }: { requestId: string; session: Session }) {
  const request = useQuery({
    queryKey: queryKeys.consent(requestId),
    queryFn: () => api.consent(requestId),
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  });
  const [redirecting, setRedirecting] = useState(false);
  const decide = useMutation({
    mutationFn: (vars: { decision: Decision; permissions: Permissions }) =>
      api.decideConsent(requestId, vars.decision, vars.permissions),
    onSuccess: (data) => {
      const target = new URL(data.redirect_url, window.location.origin);
      if (target.origin !== window.location.origin) {
        toast.error("Couldn't return to your agent", {
          description: "panda sent an unexpected address.",
        });
        return;
      }
      setRedirecting(true);
      window.location.assign(target.href);
    },
    onError: (err) => {
      toast.error("Couldn't send your decision", {
        description: err instanceof Error ? err.message : undefined,
      });
    },
  });

  if (redirecting) {
    return (
      <ConsentShell>
        <Spinner label="Returning to your agent" className="py-16" />
      </ConsentShell>
    );
  }
  if (request.isPending) return <ConsentSkeleton />;
  if (request.isError) {
    if (request.error instanceof ApiError && request.error.status === 404) {
      return (
        <ConsentShell>
          <PageState
            icon={ClockIcon}
            title="This request has expired"
            description="Go back to your agent and connect again to start a new request."
            className="py-10"
          />
        </ConsentShell>
      );
    }
    return <ErrorState error={request.error} onRetry={() => void request.refetch()} />;
  }

  return (
    <ConsentPanel
      request={request.data}
      session={session}
      pending={decide.isPending ? (decide.variables?.decision ?? null) : null}
      onDecide={(decision, permissions) => decide.mutate({ decision, permissions })}
    />
  );
}
