/** Shared building blocks for the W2 console business pages (console-ia §5, §7). */
export { ForbiddenCard } from "./ForbiddenCard";
export { PageFailureView } from "./PageFailureView";
export { RetryButton } from "./RetryButton";
export { StatusChip } from "./StatusChip";
export { useConsoleAction, type WriteAction, type WriteOutcome, type ActionError } from "@/components/actions/useWriteAction";
export { OneTimeSecretModal, type OneTimeSecret } from "./OneTimeSecretModal";
