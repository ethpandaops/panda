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
    <div className="mx-auto flex w-full max-w-4xl flex-1 flex-col justify-center pb-24">
      {signinError && !session.data ? <SignInError reason={signinError} /> : null}

      <p className="text-[17px] text-muted-foreground">
        To give your AI agent access to ethPandaOps data, send it this:
      </p>
      {info.data ? (
        <CopyField
          value={`Follow the steps at ${info.data.connect_md_url}`}
          label="Copy message"
          prominent
          className="mt-5 min-h-24 pl-6 [&_code]:text-[20px] [&_code]:leading-8 sm:[&_code]:text-[26px] sm:[&_code]:leading-9"
        />
      ) : info.isError ? (
        <p className="mt-5 text-sm text-muted-foreground">
          Couldn't load the connection details. Reload the page to try again.
        </p>
      ) : (
        <Skeleton className="mt-5 h-24 w-full" />
      )}
    </div>
  );
}

function SignInError({ reason }: { reason: string }) {
  const denied = reason === "denied";

  return (
    <Alert variant="destructive" className="mb-12">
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
