"use client";

import { useId, type ComponentProps, type ReactNode } from "react";
import { Card } from "@heroui/react";

type TitledCardBaseProps = Omit<
  ComponentProps<typeof Card>,
  "role" | "aria-labelledby" | "title" | "children"
> & {
  /** Visible title; also the accessible name of the card group. */
  title: ReactNode;
  children?: ReactNode;
};

export type TitledCardProps = TitledCardBaseProps & {
  /** Content at the end of the header row, e.g. a Select or legend. */
  headerAction?: ReactNode;
};

/**
 * Heading-shaped titled card: a HeroUI Card with `role="group"`,
 * `aria-labelledby` pointing at a `useId`-generated title id, and a
 * `Card.Header > Card.Title` heading row with optional `headerAction`.
 */
export function TitledCard({
  title,
  headerAction,
  children,
  className,
  ...cardProps
}: TitledCardProps) {
  const titleId = useId();

  return (
    <Card
      role="group"
      aria-labelledby={titleId}
      className={className}
      {...cardProps}
    >
      <Card.Header className="flex-row items-center justify-between gap-3">
        <Card.Title id={titleId} className="text-base">
          {title}
        </Card.Title>
        {headerAction}
      </Card.Header>
      {children}
    </Card>
  );
}

export type TitledTermCardProps = TitledCardBaseProps;

/**
 * Term-shaped titled card: a HeroUI Card with `role="group"` and
 * `aria-labelledby` pointing at a `useId`-generated `<dt>` id, whose body is
 * a `<dl>` of term/description pairs (KPI cards).
 */
export function TitledTermCard({
  title,
  children,
  className,
  ...cardProps
}: TitledTermCardProps) {
  const titleId = useId();

  return (
    <Card
      role="group"
      aria-labelledby={titleId}
      className={className}
      {...cardProps}
    >
      <dl className="flex flex-col gap-4">
        <dt
          id={titleId}
          className="flex items-center gap-2 text-sm font-medium leading-5 text-muted"
        >
          {title}
        </dt>
        {children}
      </dl>
    </Card>
  );
}
