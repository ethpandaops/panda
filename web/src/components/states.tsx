import { Loader2Icon, RotateCwIcon, TriangleAlertIcon, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export function PageState({
  icon: Icon,
  tone = "default",
  title,
  description,
  children,
  className,
}: {
  icon?: LucideIcon;
  tone?: "default" | "success" | "warning" | "destructive";
  title: ReactNode;
  description?: ReactNode;
  children?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("mx-auto flex max-w-sm flex-col items-center py-16 text-center", className)}>
      {Icon ? (
        <div
          className={cn(
            "mb-4 flex items-center justify-center",
            tone === "default" && "text-muted-foreground",
            tone === "success" && "text-success",
            tone === "warning" && "text-warning",
            tone === "destructive" && "text-destructive",
          )}
        >
          <Icon className="size-7" strokeWidth={1.75} />
        </div>
      ) : null}
      <h1 className="text-xl leading-7 font-semibold text-balance">{title}</h1>
      {description ? (
        <p className="mt-1.5 text-sm text-balance text-muted-foreground">{description}</p>
      ) : null}
      {children ? (
        <div className="mt-6 flex flex-wrap items-center justify-center gap-2">{children}</div>
      ) : null}
    </div>
  );
}

export function ErrorState({
  error,
  onRetry,
  title = "Something went wrong",
}: {
  error: unknown;
  onRetry?: () => void;
  title?: string;
}) {
  return (
    <PageState
      icon={TriangleAlertIcon}
      tone="destructive"
      title={title}
      description={error instanceof Error ? error.message : "An unexpected error occurred."}
    >
      {onRetry ? (
        <Button variant="outline" size="sm" onClick={onRetry}>
          <RotateCwIcon /> Try again
        </Button>
      ) : null}
    </PageState>
  );
}

export function Spinner({ label, className }: { label: string; className?: string }) {
  return (
    <div
      role="status"
      className={cn(
        "flex items-center justify-center gap-2 py-24 text-sm text-muted-foreground",
        className,
      )}
    >
      <Loader2Icon className="size-4 animate-spin" />
      {label}
    </div>
  );
}
