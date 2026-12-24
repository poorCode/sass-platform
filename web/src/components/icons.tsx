import type { ComponentPropsWithoutRef, ReactNode } from "react";

/**
 * Project-owned 16px stroke icon set.
 *
 * Icons are authored here as plain SVG path data (24×24 viewBox, currentColor
 * stroke) so the app carries no icon-library dependency. Every icon renders at
 * 16px by default.
 *
 * Icons referenced by retained code live here.
 */
export type IconProps = Omit<ComponentPropsWithoutRef<"svg">, "viewBox" | "children">;

function Icon({
  children,
  ...props
}: IconProps & { children: ReactNode }) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 24 24"
      width={16}
      height={16}
      fill="none"
      stroke="currentColor"
      strokeWidth={2.25}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
      {...props}
    >
      {children}
    </svg>
  );
}

export function HomeIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <path d="M3 10.5 12 3l9 7.5" />
      <path d="M5 9.5V19a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V9.5" />
      <path d="M9.5 21v-5.5a1 1 0 0 1 1-1h3a1 1 0 0 1 1 1V21" />
    </Icon>
  );
}

export function PanelLeftIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <rect x="3" y="4.5" width="18" height="15" rx="2" />
      <path d="M9.5 4.5v15" />
    </Icon>
  );
}

export function MenuIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <path d="M4 6h16" />
      <path d="M4 12h16" />
      <path d="M4 18h16" />
    </Icon>
  );
}

export function ArrowUpIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <path d="M12 19V5" />
      <path d="m8 9 4-4 4 4" />
    </Icon>
  );
}

export function ArrowDownIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <path d="M12 5v14" />
      <path d="m8 15 4 4 4-4" />
    </Icon>
  );
}

/** Sort-direction chevron (points up for ascending; rotates 180° for descending). */
export function ChevronUpIcon(props: IconProps) {
  return (
    <Icon {...props}>
      <path d="m2.5 15.5 9.5-9 9.5 9" />
    </Icon>
  );
}
