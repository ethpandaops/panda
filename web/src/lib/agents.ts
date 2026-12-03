import type { Agent } from "@/lib/api";

export const kindDescription: Record<Agent["kind"], string> = {
  client_metadata: "Identified by a document hosted on its domain.",
  registered: "Registered itself with panda. Its name is self-reported.",
  device: "Connected with a device code. Its name is self-reported.",
};
