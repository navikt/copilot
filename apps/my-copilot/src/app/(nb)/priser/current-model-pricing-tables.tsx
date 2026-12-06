import { Suspense } from "react";
import { connection } from "next/server";
import { getOsloDate } from "@/lib/model-pricing-helpers";
import { ModelPricingTables } from "./model-pricing-tables";

async function RequestPricingTables({ only }: { only?: string[] }) {
  await connection();
  return <ModelPricingTables only={only} asOfDate={getOsloDate()} />;
}

export function CurrentModelPricingTables({ only }: { only?: string[] }) {
  return (
    <Suspense fallback={null}>
      <RequestPricingTables only={only} />
    </Suspense>
  );
}
