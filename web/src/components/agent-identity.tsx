import { BadgeCheckIcon, ShieldAlertIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { kindDescription } from "@/lib/agents";
import type { Agent } from "@/lib/api";
import { cn } from "@/lib/utils";

export function AgentHost({ agent, className }: { agent: Agent; className?: string }) {
  if (agent.verified && agent.host) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span
            tabIndex={0}
            className={cn(
              "inline-flex items-center gap-1 rounded-sm text-xs text-muted-foreground outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50",
              className,
            )}
          >
            <BadgeCheckIcon className="size-3.5 text-success" aria-hidden />
            <span className="sr-only">Verified domain:</span>
            {agent.host}
          </span>
        </TooltipTrigger>
        <TooltipContent>Verified domain</TooltipContent>
      </Tooltip>
    );
  }
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge
          variant="warning"
          tabIndex={0}
          className={cn("h-[18px] cursor-default px-1.5 text-[11px]", className)}
        >
          <ShieldAlertIcon aria-hidden />
          Unverified
        </Badge>
      </TooltipTrigger>
      <TooltipContent className="max-w-60">{kindDescription[agent.kind]}</TooltipContent>
    </Tooltip>
  );
}
