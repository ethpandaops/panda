import { CircleAlertIcon } from "lucide-react";
import { CopyField } from "@/components/copy-field";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Skeleton } from "@/components/ui/skeleton";
import { useInfo, useSession } from "@/lib/queries";

export function HomePage() {
  const session = useSession();
  const info = useInfo();
  const signinError = new URLSearchParams(window.location.search).get("signin_error");

  return (
    <div className="flex flex-1 flex-col items-center justify-center pb-24 text-center">
      {signinError && !session.data ? <SignInError reason={signinError} /> : null}

      <h1 className="max-w-[20ch] text-[32px] leading-[1.15] font-semibold tracking-[-0.02em] text-balance sm:text-[44px]">
        Connect your agent to ethPandaOps data
      </h1>

      <div className="mt-10 w-full max-w-2xl text-left">
        {info.data ? (
          <CopyField
            value={`Follow the steps at ${info.data.connect_md_url}`}
            label="Copy message"
            prominent
          />
        ) : info.isError ? (
          <p className="text-center text-sm text-muted-foreground">
            Couldn't load the connection details. Reload the page to try again.
          </p>
        ) : (
          <Skeleton className="h-14 w-full" />
        )}
      </div>
    </div>
  );
}

function SignInError({ reason }: { reason: string }) {
  const denied = reason === "denied";

  return (
    <Alert variant="destructive" className="mb-12 max-w-xl text-left">
      <CircleAlertIcon />
      <AlertTitle>{denied ? "Sign-in was refused" : "Sign-in didn't complete"}</AlertTitle>
      <AlertDescription>
        {denied
          ? "Your GitHub account isn't in an organisation that has panda access."
          : "Something went wrong while signing you in. Try again."}
      </AlertDescription>
    </Alert>
  );
}
