import { delay, http, HttpResponse } from "msw";
import { API_BASE, type Connection, type Permissions } from "@/lib/api";
import * as fixtures from "@/mocks/fixtures";

export type Scenario = "default" | "empty" | "signedout" | "error" | "user";

const SCENARIO_KEY = "panda-mock-scenario";

export function getScenario(): Scenario {
  return (sessionStorage.getItem(SCENARIO_KEY) as Scenario | null) ?? "default";
}

export function setScenario(scenario: Scenario) {
  sessionStorage.setItem(SCENARIO_KEY, scenario);
}

let store: Connection[] | null = null;

function connections() {
  store ??= getScenario() === "empty" ? [] : fixtures.connections();
  return store;
}

const api = (path: string) => `${API_BASE}${path}`;

function error(status: number, code: string, message: string) {
  return HttpResponse.json({ error: code, message }, { status });
}

function guard() {
  const scenario = getScenario();
  if (scenario === "signedout") return error(401, "unauthorized", "Sign in to continue.");
  if (scenario === "error") {
    return error(500, "internal", "panda couldn't complete the request. Try again in a moment.");
  }
  return null;
}

function session() {
  return getScenario() === "user" ? fixtures.userSession : fixtures.adminSession;
}

export const handlers = [
  http.get(api("/info"), async () => {
    await delay(120);
    return HttpResponse.json(fixtures.info);
  }),

  http.get(api("/session"), async () => {
    await delay(150);
    if (getScenario() === "signedout") return error(401, "unauthorized", "Sign in to continue.");
    return HttpResponse.json(session());
  }),

  http.post("/auth/logout", async () => {
    await delay(200);
    setScenario("signedout");
    return new HttpResponse(null, { status: 204 });
  }),

  http.get(api("/connections"), async () => {
    await delay(350);
    return guard() ?? HttpResponse.json({ connections: connections() });
  }),

  http.get(api("/access"), async () => {
    await delay(300);
    return guard() ?? HttpResponse.json(fixtures.access);
  }),

  http.patch(api("/connections/:id"), async ({ params, request }) => {
    await delay(400);
    const blocked = guard();
    if (blocked) return blocked;
    const body = (await request.json()) as { permissions: Permissions };
    const conn = connections().find((c) => c.id === params.id);
    if (!conn) return error(404, "not_found", "That connection no longer exists.");
    conn.permissions = body.permissions;
    return HttpResponse.json(conn);
  }),

  http.delete(api("/connections/:id"), async ({ params }) => {
    await delay(400);
    const blocked = guard();
    if (blocked) return blocked;
    store = connections().filter((c) => c.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),

  http.delete(api("/connections"), async () => {
    await delay(400);
    const blocked = guard();
    if (blocked) return blocked;
    store = [];
    return new HttpResponse(null, { status: 204 });
  }),

  http.get(api("/consent/:id"), async ({ params }) => {
    await delay(300);
    const blocked = guard();
    if (blocked) return blocked;
    const req = fixtures.consentRequests()[params.id as string];
    return req
      ? HttpResponse.json(req)
      : error(404, "not_found", "This request has expired or does not exist.");
  }),

  http.post(api("/consent/:id"), async ({ params }) => {
    await delay(500);
    const blocked = guard();
    if (blocked) return blocked;
    if (!fixtures.consentRequests()[params.id as string]) {
      return error(404, "not_found", "This request has expired.");
    }
    return HttpResponse.json({ redirect_url: "/?mock=default" });
  }),

  http.get(api("/device/:code"), async ({ params }) => {
    await delay(300);
    const blocked = guard();
    if (blocked) return blocked;
    const req = fixtures.deviceRequests()[params.code as string];
    return req
      ? HttpResponse.json(req)
      : error(404, "not_found", "That code is invalid or has expired.");
  }),

  http.post(api("/device/:code"), async ({ params }) => {
    await delay(500);
    const blocked = guard();
    if (blocked) return blocked;
    if (!fixtures.deviceRequests()[params.code as string]) {
      return error(404, "not_found", "That code is invalid or has expired.");
    }
    return HttpResponse.json({ agent_waiting: true });
  }),

  http.get(api("/admin/usage"), async () => {
    await delay(400);
    const blocked = guard();
    if (blocked) return blocked;
    if (!session().is_admin) return error(403, "forbidden", "Admins only.");
    return HttpResponse.json(fixtures.usage());
  }),
];
