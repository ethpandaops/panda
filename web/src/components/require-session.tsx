import { useEffect, type ReactNode } from "react";
import { ErrorState, Spinner } from "@/components/states";
import { loginUrl, type Session } from "@/lib/api";
import { useSession } from "@/lib/queries";

export function RequireSession({
  children,
  fallback,
}: {
  children: (session: Session) => ReactNode;
  fallback?: ReactNode;
}) {
  const session = useSession();
  const signedOut = session.isSuccess && session.data === null;

  useEffect(() => {
    if (signedOut) window.location.assign(loginUrl());
  }, [signedOut]);

  if (session.isPending) return fallback ?? <Spinner label="Loading" />;
  if (session.isError) {
    return <ErrorState error={session.error} onRetry={() => void session.refetch()} />;
  }
  if (session.data === null) return <Spinner label="Redirecting to sign in" />;
  return children(session.data);
}
