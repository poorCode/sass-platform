import { PageContainer } from "@/components/shell/PageContainer";
import { ErrorAlert } from "@/components/ui";
import { isForbiddenFailure, type PageFailure } from "@/lib/pageResult";
import { ForbiddenCard } from "./ForbiddenCard";
import { RetryButton } from "./RetryButton";

/**
 * Page-level failure view for console Server Component pages (console-ia §7):
 * a 403 renders the no-permission card; any other failure renders the inline
 * error card with a retry button. Pages return
 * `<PageFailureView failure={failure} />` instead of re-assembling the two
 * branches themselves.
 */
export function PageFailureView({ failure }: { failure: PageFailure }) {
  if (isForbiddenFailure(failure)) {
    return (
      <PageContainer width="wide">
        <ForbiddenCard message={failure.message} requestId={failure.requestId} />
      </PageContainer>
    );
  }
  return (
    <PageContainer width="wide">
      <ErrorAlert message={failure.message} requestId={failure.requestId} />
      <div>
        <RetryButton />
      </div>
    </PageContainer>
  );
}
