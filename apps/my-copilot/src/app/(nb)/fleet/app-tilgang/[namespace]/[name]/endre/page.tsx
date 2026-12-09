import type { Metadata } from "next";
import { fleetRobots } from "../../../../frame";
import { BindingFormPage } from "../../../form-page";

export const metadata: Metadata = { title: "Endre App-tilgang", robots: fleetRobots };

type Props = { params: Promise<{ namespace: string; name: string }> };

export default async function EditBindingPage({ params }: Props) {
  const { namespace, name } = await params;
  return <BindingFormPage namespace={namespace} name={name} />;
}
