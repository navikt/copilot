import { fleetV1 } from "@/lib/fleet-v1/service";

type Context = { params: Promise<{ team: string; name: string }> };

export async function GET(request: Request, { params }: Context) {
  return fleetV1(request, await params);
}
