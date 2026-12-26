"use client";

import { useCallback, useState } from "react";
import { TitledCard } from "@/components/ui";
import type { OpsModelItem } from "@/lib/opsModel";
import { ModelEditForm } from "./ModelEditForm";
import { ModelStatusActions } from "./ModelStatusActions";
import { PriceVersionsCard } from "./PriceVersionsCard";

/**
 * Client coordinator for `/ops/models/[id]`: holds the latest model (version,
 * status, deprecated_at, prices) so a status transition immediately after a
 * basic-info save uses the fresh optimistic-lock `version` instead of racing
 * the server refresh. Refreshed server props with a newer version replace the
 * local copy.
 */
export function ModelDetailClient({ model }: { model: OpsModelItem }) {
  const [current, setCurrent] = useState(model);
  const [serverModel, setServerModel] = useState(model);
  // Any refreshed server prop (new version, new prices, changed status)
  // replaces the local copy.
  if (model !== serverModel) {
    setServerModel(model);
    setCurrent(model);
  }

  const onUpdated = useCallback((updated: OpsModelItem) => {
    setCurrent((prev) => ({ ...prev, ...updated }));
  }, []);

  return (
    <>
      <ModelStatusActions model={current} onUpdated={onUpdated} />
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <TitledCard title="基本信息">
          <ModelEditForm model={current} onUpdated={onUpdated} />
        </TitledCard>
        <PriceVersionsCard model={current} />
      </div>
    </>
  );
}
