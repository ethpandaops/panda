import { CircleAlertIcon } from "lucide-react";
import { CopyField } from "@/components/copy-field";
import { PandaMark } from "@/components/wordmark";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Skeleton } from "@/components/ui/skeleton";
import { useInfo, useSession } from "@/lib/queries";

export function HomePage() {
  const session = useSession();
  const info = useInfo();
  const signinError = new URLSearchParams(window.location.search).get("signin_error");

  return (
    <div className="flex flex-1 flex-col items-center justify-center pb-16 text-center">
      {signinError && !session.data ? <SignInError reason={signinError} /> : null}

      <PandaMark className="size-16" />
      <h1 className="mt-8 max-w-[18ch] text-[36px] leading-[1.1] font-semibold tracking-[-0.02em] text-balance sm:text-[52px]">
        panda is your gateway to ethPandaOps data
      </h1>

      <div className="mt-12 w-full max-w-3xl text-left">
        <p className="mb-2 text-center text-sm text-muted-foreground">Copy this to your agent</p>
        {info.data ? (
          <CopyField
            value={`Connect to panda by following ${info.data.connect_md_url}`}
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
