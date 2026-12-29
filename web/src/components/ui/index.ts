/**
 * Console UI primitives: reusable building blocks owned by this app and
 * composed into pages (docs/architecture/console-ia.md §6).
 */
export { Kpi, KpiGroup, type KpiGroupProps, type KpiProps, type KpiTrend } from "./Kpi";
export {
  TrendChip,
  type TrendChipColor,
  type TrendChipProps,
  type TrendChipVariant,
} from "./TrendChip";
export {
  TitledCard,
  TitledTermCard,
  type TitledCardProps,
  type TitledTermCardProps,
} from "./TitledCard";
export { SortableTable } from "./SortableTable";
export type {
  SortableTableColumn,
  SortableTableProps,
  SortableTableSort,
  SortDirection,
} from "./SortableTable";
export { RowActionButtons } from "./RowActionButtons";
export type { RowActionButton } from "./RowActionButtons";
export { FilterCapsule, type FilterCapsuleOption, type FilterCapsuleProps } from "./FilterCapsule";
export { ClearFiltersButton } from "./ClearFiltersButton";
export { SearchCapsule, type SearchCapsuleProps } from "./SearchCapsule";
export {
  DateRangeField,
  DateTimeField,
  type DateRangeFieldProps,
  type DateTimeFieldProps,
} from "./DateRangeField";
export {
  TimeRangeCapsule,
  type TimeRangeCapsuleProps,
  type TimeRangePreset,
} from "./TimeRangeCapsule";
export {
  InitialsAvatar,
  AVATAR_TONE_GRADIENT,
  type AvatarTone,
  type InitialsAvatarProps,
} from "./avatar";
export { Modal, type ModalProps } from "./Modal";
export { AlertDialog, type AlertDialogProps, type AlertDialogStatus } from "./AlertDialog";
export {
  ToastProvider,
  toast,
  showToast,
  showSuccessToast,
  showErrorToast,
  showInfoToast,
  showWarningToast,
  type ToastOptions,
  type ToastPlacement,
} from "./Toast";
export { Tooltip, type TooltipProps } from "./Tooltip";
export { ThemeToggle } from "./ThemeToggle";
export { Pagination, pageWindow, type PaginationProps } from "./Pagination";
export { EmptyState, type EmptyStateProps } from "./EmptyState";
export { Skeleton, SkeletonLines, type SkeletonProps } from "./Skeleton";
export { Spinner, type SpinnerProps } from "./Spinner";
export { CopyButton, type CopyButtonProps } from "./CopyButton";
export { ErrorAlert } from "./ErrorAlert";
export { CodeBlock, type CodeBlockProps } from "./CodeBlock";
export { FormField, type FormFieldProps } from "./FormField";
