import { fleetV1 } from "@/lib/fleet-v1/service";

export function GET(request: Request) {
  return fleetV1(request);
}

export function POST(request: Request) {
  return fleetV1(request);
}
