import type { Metadata } from "next";
import { fleetRobots } from "../../../frame";
import { BindingFormPage } from "../../form-page";

export const metadata: Metadata = { title: "Ny App-tilgang", robots: fleetRobots };

type Props = { params: Promise<{ namespace: string }>; searchParams: Promise<{ profil?: string }> };

export default async function NewBindingPage({ params, searchParams }: Props) {
  const [{ namespace }, { profil }] = await Promise.all([params, searchParams]);
  return <BindingFormPage namespace={namespace} profile={profil} />;
}
