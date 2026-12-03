import { Link, useRouterState } from "@tanstack/react-router";
import { BarChart3Icon, LogOutIcon, PlugIcon } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { UserAvatar } from "@/components/user-avatar";
import { Wordmark } from "@/components/wordmark";
import { api, loginUrl, type Session } from "@/lib/api";
import { useSession } from "@/lib/queries";

const navLinkClass =
  "inline-flex h-8 items-center rounded-md px-3 text-sm font-medium text-muted-foreground transition-colors outline-none hover:bg-secondary/60 hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50";
const navLinkActive = { className: "bg-secondary text-foreground! hover:bg-secondary" };

export function AppHeader() {
  const session = useSession();
  const user = session.data;

  return (
    <header className="sticky top-0 z-40 border-b bg-background/85 backdrop-blur-md supports-[backdrop-filter]:bg-background/70">
      <div className="mx-auto flex h-14 max-w-5xl items-center gap-2 px-4 sm:px-6">
        <Link
          to="/"
          className="-ml-1 flex h-9 items-center rounded-md px-1 outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
          aria-label="panda home"
        >
          <Wordmark />
        </Link>
        {user ? (
          <nav aria-label="Main" className="ml-5 hidden items-center gap-1 sm:flex">
            <Link to="/connections" className={navLinkClass} activeProps={navLinkActive}>
              Connections
            </Link>
            {user.is_admin ? (
              <Link to="/admin" className={navLinkClass} activeProps={navLinkActive}>
                Admin
              </Link>
            ) : null}
          </nav>
        ) : null}
        <div className="ml-auto flex items-center gap-2">
          <ThemeToggle />
          {session.isPending ? (
            <Skeleton className="size-7 rounded-full" />
          ) : user ? (
            <UserMenu session={user} />
          ) : session.isError ? null : (
            <SignInButton />
          )}
        </div>
      </div>
    </header>
  );
}

function SignInButton() {
  const location = useRouterState({ select: (s) => s.location });
  return (
    <Button asChild size="sm" variant="outline">
      <a href={loginUrl(location.href)}>Sign in</a>
    </Button>
  );
}

function UserMenu({ session }: { session: Session }) {
  const [signingOut, setSigningOut] = useState(false);

  async function signOut() {
    setSigningOut(true);
    try {
      await api.logout();
      window.location.assign("/");
    } catch (err) {
      setSigningOut(false);
      toast.error(err instanceof Error ? err.message : "Could not sign out.");
    }
  }

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className="flex rounded-full outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
          aria-label={`Account: ${session.username}`}
        >
          <UserAvatar session={session} />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-56">
        <DropdownMenuLabel className="flex items-center gap-2.5 py-2 font-normal">
          <UserAvatar session={session} className="size-8" />
          <div className="min-w-0">
            {session.name ? (
              <div className="truncate text-sm font-medium">{session.name}</div>
            ) : null}
            <div className="truncate text-xs text-muted-foreground">@{session.username}</div>
          </div>
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuGroup className="sm:hidden">
          <DropdownMenuItem asChild>
            <Link to="/connections">
              <PlugIcon /> Connections
            </Link>
          </DropdownMenuItem>
          {session.is_admin ? (
            <DropdownMenuItem asChild>
              <Link to="/admin">
                <BarChart3Icon /> Admin
              </Link>
            </DropdownMenuItem>
          ) : null}
          <DropdownMenuSeparator />
        </DropdownMenuGroup>
        <DropdownMenuItem
          disabled={signingOut}
          onSelect={(e) => {
            e.preventDefault();
            void signOut();
          }}
        >
          <LogOutIcon /> {signingOut ? "Signing out…" : "Sign out"}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
