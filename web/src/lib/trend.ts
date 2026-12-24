/** Trend direction colours shared by KPI/stat data and TrendChip: green up, red down, neutral grey. */
export type TrendColor = "success" | "danger" | "neutral";

/** A trend figure shown beside a KPI or stat value: direction colour and percentage copy. */
export type Trend = {
  color: TrendColor;
  /** Percentage copy, e.g. "3.3%" or "−2.1%". */
  value: string;
};