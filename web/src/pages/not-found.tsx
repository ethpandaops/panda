import { Link, useRouterState } from "@tanstack/react-router";
import { CompassIcon } from "lucide-react";
import { PageState } from "@/components/states";
import { Button } from "@/components/ui/button";

export function NotFoundPage() {
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  return (
    <PageState
      icon={CompassIcon}
      title="Page not found"
      description={
        <>
          Nothing lives at{" "}
          <code className="rounded bg-secondary px-1.5 py-0.5 font-mono text-[13px] [overflow-wrap:anywhere] text-foreground">
            {pathname}
          </code>
          .
        </>
      }
    >
      <Button asChild variant="outline" size="sm">
        <Link to="/">Go home</Link>
      </Button>
    </PageState>
  );
}
