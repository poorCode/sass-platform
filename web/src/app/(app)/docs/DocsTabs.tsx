"use client";

import { useState, type ReactNode } from "react";
import { cn } from "@heroui/react";

export type DocsTab = {
  id: string;
  label: string;
  content: ReactNode;
};

/**
 * Client tab list for the /docs quick-start code samples (curl / Python /
 * Node). Each panel keeps its CodeBlock (with its own copy button) mounted
 * only while active so the page stays light.
 */
export function DocsTabs({ tabs, ariaLabel = "快速开始示例" }: { tabs: DocsTab[]; ariaLabel?: string }) {
  const [active, setActive] = useState(tabs[0]?.id ?? "");
  return (
    <div className="flex flex-col gap-3">
      <div role="tablist" aria-label={ariaLabel} className="inline-flex self-start rounded-xl bg-default p-1">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            id={`docs-tab-${tab.id}`}
            aria-selected={active === tab.id}
            aria-controls={`docs-panel-${tab.id}`}
            onClick={() => setActive(tab.id)}
            className={cn(
              "h-8 rounded-lg px-3 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-focus",
              active === tab.id ? "bg-surface text-foreground" : "text-muted hover:text-foreground",
            )}
          >
            {tab.label}
          </button>
        ))}
      </div>
      {tabs.map((tab) =>
        active === tab.id ? (
          <div
            key={tab.id}
            role="tabpanel"
            id={`docs-panel-${tab.id}`}
            aria-labelledby={`docs-tab-${tab.id}`}
            className="flex flex-col gap-3"
          >
            {tab.content}
          </div>
        ) : null,
      )}
    </div>
  );
}
