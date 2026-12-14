import { setupWorker } from "msw/browser";
import { handlers, setScenario, type Scenario } from "@/mocks/handlers";

const scenarios: Scenario[] = ["default", "empty", "signedout", "error", "user"];

export async function startMocks() {
  const requested = new URLSearchParams(window.location.search).get("mock");
  if (requested && (scenarios as string[]).includes(requested)) {
    setScenario(requested as Scenario);
  }
  await setupWorker(...handlers).start({
    onUnhandledRequest: "bypass",
    quiet: true,
  });
}
