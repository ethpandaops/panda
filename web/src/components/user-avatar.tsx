import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import type { Session } from "@/lib/api";
import { cn } from "@/lib/utils";

type AvatarPerson = Pick<Session, "username" | "name" | "avatar_url">;

function initials(session: AvatarPerson) {
  const source = session.name?.trim() || session.username;
  const parts = source.split(/\s+/).filter(Boolean);
  const letters =
    parts.length > 1 ? (parts[0]?.[0] ?? "") + (parts.at(-1)?.[0] ?? "") : source.slice(0, 2);
  return letters.toUpperCase();
}

export function UserAvatar({ session, className }: { session: AvatarPerson; className?: string }) {
  return (
    <Avatar className={cn("size-7 text-[11px]", className)}>
      {session.avatar_url ? <AvatarImage src={session.avatar_url} alt="" /> : null}
      <AvatarFallback className="bg-secondary text-[length:inherit] leading-none font-semibold text-secondary-foreground/80">
        {initials(session)}
      </AvatarFallback>
    </Avatar>
  );
}
