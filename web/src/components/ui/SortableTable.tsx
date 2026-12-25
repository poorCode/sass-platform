"use client";

import type { ReactNode } from "react";
import { useMemo, useState } from "react";
import { Table, cn } from "@heroui/react";
import { ChevronUpIcon } from "@/components/icons";
import type { SortDirection } from "@/lib/sort";

export type { SortDirection };

/** Current sort column (a column id) and direction. */
export type SortableTableSort = {
  column: string;
  direction: SortDirection;
};

export type SortableTableColumn<T> = {
  /** Stable column id, also passed to `compare` for sortable columns. */
  id: string;
  /** Visible header label, e.g. "Member". */
  header: string;
  /**
   * Sortable headers expose a sort control that toggles asc ↔ desc and show a
   * direction chevron; non-sortable headers render as plain text.
   */
  sortable?: boolean;
  /** Marks the row-header column (the row's key cell, e.g. Worker ID). */
  isRowHeader?: boolean;
  /** Renders the cell content for a row. */
  render: (row: T) => ReactNode;
};

export type SortableTableProps<T> = {
  /** Accessible name of the grid, e.g. "API Keys". */
  ariaLabel: string;
  /** Data columns in display order (the row-actions column is added via `renderRowActions`). */
  columns: readonly SortableTableColumn<T>[];
  /** Rows to display; sorted internally by the active column comparator. */
  rows: readonly T[];
  /** Stable row key (React key + React Aria row id). */
  getRowKey: (row: T) => string | number;
  /** Initial sort; omit for an unsorted table (first click sorts ascending). */
  defaultSort?: SortableTableSort;
  /**
   * Comparator factory for sortable columns: receives the clicked column id
   * and direction, returns a comparator, or undefined to leave the rows as-is
   * (e.g. a column whose values are all equal).
   */
  compare?: (
    columnId: string,
    direction: SortDirection,
  ) => ((a: T, b: T) => number) | undefined;
  /** Optional trailing row-actions column: renders each row's action buttons. */
  renderRowActions?: (row: T) => ReactNode;
  /** Header label of the row-actions column (default "操作"). */
  rowActionsHeader?: string;
  /** Extra class on the <table> element (e.g. "min-w-[880px]" for horizontal scroll). */
  tableClassName?: string;
};

/**
 * SortableTable Primitive built on the open-source HeroUI Table.
 *
 * - Column headers marked `sortable` toggle asc ↔ desc on click (a new column
 *   starts ascending) and show a direction chevron; other headers are plain.
 * - Sorting is controlled by the `compare` comparator factory so every route
 *   supplies its own pure comparators (Vitest-tested).
 * - A trailing row-actions column is rendered from `renderRowActions`.
 * - An empty row set renders only the header row — no empty-state message.
 * - The table scrolls horizontally inside its container when the `<table>`
 *   is wider than the viewport (give `tableClassName` a `min-w-[…]`).
 */
export function SortableTable<T>({
  ariaLabel,
  columns,
  rows,
  getRowKey,
  defaultSort,
  compare,
  renderRowActions,
  rowActionsHeader = "操作",
  tableClassName,
}: SortableTableProps<T>) {
  const [sort, setSort] = useState<SortableTableSort | undefined>(defaultSort);

  const sortedRows = useMemo(() => {
    if (!sort || !compare) return [...rows];
    const comparator = compare(sort.column, sort.direction);
    if (!comparator) return [...rows];
    return [...rows].sort(comparator);
  }, [rows, sort, compare]);

  return (
    <Table role="group" aria-label={`${ariaLabel} table`}>
      <Table.ScrollContainer
        role="group"
        aria-label={`${ariaLabel} table scroller`}
      >
        <Table.Content
          aria-label={ariaLabel}
          className={cn("w-full", tableClassName)}
          sortDescriptor={sort}
          onSortChange={(descriptor) =>
            setSort({
              column: String(descriptor.column),
              direction: descriptor.direction as SortDirection,
            })
          }
        >
          <Table.Header>
            {columns.map((column) => (
              <Table.Column
                key={column.id}
                id={column.id}
                isRowHeader={column.isRowHeader}
                allowsSorting={column.sortable}
              >
                {column.sortable
                  ? ({ sortDirection }: { sortDirection?: SortDirection }) => (
                      <Table.SortableColumnHeader
                        sortDirection={sortDirection}
                        indicator={<ChevronUpIcon className="size-3.5" />}
                        className="justify-start gap-1"
                      >
                        {column.header}
                      </Table.SortableColumnHeader>
                    )
                  : column.header}
              </Table.Column>
            ))}
            {renderRowActions ? (
              <Table.Column id="actions" className="text-end">
                {rowActionsHeader}
              </Table.Column>
            ) : null}
          </Table.Header>

          <Table.Body>
            {sortedRows.map((row) => {
              const key = getRowKey(row);
              return (
                <Table.Row key={String(key)} id={key}>
                  {columns.map((column) => (
                    <Table.Cell key={column.id} className="py-2.5">
                      {column.render(row)}
                    </Table.Cell>
                  ))}
                  {renderRowActions ? (
                    <Table.Cell className="py-2.5 px-4">
                      {renderRowActions(row)}
                    </Table.Cell>
                  ) : null}
                </Table.Row>
              );
            })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  );
}